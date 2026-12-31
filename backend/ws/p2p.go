package ws

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/jackc/pgx/v5"

	"server-monitor/shared"
)

func (h *AgentHub) recordP2PStatus(ctx context.Context, ac *agentConn, st shared.P2PStatusUpdate) {
	if st.Status == "transferring" {
		if st.Preparing {
			// A checksum heartbeat must not reset counters or revive a
			// transfer that has already started sending its payload.
			_, err := h.pool.Exec(ctx, `UPDATE file_transfers SET last_progress_at=now(),status='transferring'
				WHERE id=$1 AND source_server_id=$2 AND status IN ('transferring','result_unknown')
				AND bytes_transferred=0 AND file_size=0 AND sha256=''`, st.TransferID, ac.serverID)
			if err != nil {
				log.Printf("[p2p] preparation %d: %v", st.TransferID, err)
			}
			return
		}
		// The initial header carries the file size and digest before any bytes
		// have been sent. Only advancing the counter proves fresh progress.
		_, err := h.pool.Exec(ctx, `
			UPDATE file_transfers SET status='transferring', file_size=$3, bytes_transferred=$4,
				sha256=$5, entry_type=coalesce(nullif($6,''),entry_type),
				last_progress_at=CASE WHEN $4>bytes_transferred THEN now() ELSE last_progress_at END
			WHERE id=$1 AND source_server_id=$2 AND status IN ('transferring','result_unknown')
			  AND ($4>bytes_transferred OR (status='transferring' AND bytes_transferred=0
			       AND $4=0 AND file_size=0 AND $3>0))
		`, st.TransferID, ac.serverID, st.FileSize, st.BytesTransferred, st.SHA256, st.EntryType)
		if err != nil {
			log.Printf("[p2p] progress %d: %v", st.TransferID, err)
		}
		return
	}

	ack := shared.P2PStatusAck{TransferID: st.TransferID, Reported: st.Status}
	var queryTarget int
	err := pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error {
		// Both agents may report concurrently. Serialize the decision, the
		// transfer update and its audit entries on the same row.
		var source, target, reporter int
		var size, bytes int64
		var hash, kind string
		var cancelled bool
		err := tx.QueryRow(ctx, `
			SELECT source_server_id, target_server_id, status, coalesce(result_server_id,0),
			       file_size, bytes_transferred, sha256, entry_type, cancel_requested_at IS NOT NULL
			FROM file_transfers WHERE id=$1 AND $2 IN (source_server_id,target_server_id) FOR UPDATE
		`, st.TransferID, ac.serverID).Scan(&source, &target, &ack.Status, &reporter, &size, &bytes, &hash, &kind, &cancelled)
		if errors.Is(err, pgx.ErrNoRows) {
			// A row can also be invisible because this agent is not a party
			// to the transfer. Only a confirmed absence retires the report.
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM file_transfers WHERE id=$1)`, st.TransferID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				ack.Outcome = "missing"
			}
			return nil
		}
		if err != nil {
			return err
		}
		if ac.serverID == source && st.Status != "failed" {
			return nil
		}

		switch ack.Status {
		case "pending", "transferring", "result_unknown":
			if st.Status == "cancelled" {
				return nil
			}
		case "cancel_requested", "cancel_unknown":
			if ac.serverID == source {
				// A sender error during cancellation says nothing about publication.
				ack.Outcome = "ignored"
				return nil
			}
		case "completed", "failed", "cancelled":
			if ack.Status == st.Status && (st.Status != "completed" ||
				(size == st.FileSize && bytes == st.BytesTransferred && hash == st.SHA256 && (st.EntryType == "" || kind == st.EntryType))) {
				ack.Outcome = "duplicate"
				return nil
			}
			if ac.serverID == source && cancelled {
				// A late sender abort after cancellation says nothing about publication.
				ack.Outcome = "ignored"
				return nil
			}
			ack.Outcome = "conflict"
			details := fmt.Sprintf("№%d · В БД %s, агент %d сообщил %s", st.TransferID, ack.Status, ac.serverID, st.Status)
			tag, err := tx.Exec(ctx, `
				INSERT INTO audit_logs(username,action,target_server_id,details,result)
				SELECT 'agent','p2p_conflict',$1,$2,'error'
				WHERE NOT EXISTS (SELECT FROM audit_logs WHERE action='p2p_conflict' AND details=$2)
			`, target, details)
			if err != nil {
				return err
			}
			if tag.RowsAffected() > 0 {
				queryTarget = target
			}
			// A sender can lose the connection after the receiver published the
			// file. Only that receiver can supersede the sender's failure.
			if ack.Status != "failed" || reporter != source || st.Status != "completed" || ac.serverID != target {
				return nil
			}
		default:
			return nil
		}
		if err := saveP2PResult(ctx, tx, ac.serverID, st); err != nil {
			return err
		}
		ack.Status = st.Status
		if ack.Outcome == "" {
			ack.Outcome = "saved"
		}
		return nil
	})
	if err != nil {
		log.Printf("[p2p] result %d: %v", st.TransferID, err)
		return
	}
	if ac.p2pAck && ack.Outcome != "" {
		if err := ac.writeJSON(shared.Envelope{Type: shared.MsgP2PStatusAck, Payload: ack}); err != nil {
			ac.conn.Close()
		}
	}
	if queryTarget != 0 {
		_ = h.SendOneWay(queryTarget, shared.Envelope{Type: shared.MsgP2PStatusQuery,
			Payload: shared.P2PTransferRef{TransferID: st.TransferID}})
	}
}

func saveP2PResult(ctx context.Context, tx pgx.Tx, serverID int, st shared.P2PStatusUpdate) error {
	_, err := tx.Exec(ctx, `WITH changed AS (
		UPDATE file_transfers SET status=$2::text, result_server_id=$3, completed_at=now(),
			file_size=CASE WHEN $2='completed' THEN $4 ELSE file_size END,
			bytes_transferred=CASE WHEN $2='completed' THEN $5 ELSE bytes_transferred END,
			sha256=CASE WHEN $2='completed' THEN $6 ELSE sha256 END,
			entry_type=coalesce(nullif($7,''),entry_type), error_message=$8
		WHERE id=$1
		RETURNING id,initiated_by,source_server_id,status,cancel_requested_at)
		INSERT INTO audit_logs(user_id,username,action,target_server_id,details,result)
		SELECT CASE WHEN changed.status<>'cancelled' THEN initiated_by END,
			CASE WHEN changed.status='cancelled' THEN 'agent' ELSE COALESCE(u.username,'agent') END,
			CASE WHEN changed.status='cancelled' THEN 'p2p_cancel' ELSE 'p2p_transfer' END,
			source_server_id, '№'||changed.id||CASE
				WHEN changed.status='completed' AND cancel_requested_at IS NOT NULL THEN ' · Завершено до отмены'
				WHEN changed.status='failed' THEN ' · '||$8 ELSE '' END,
			CASE WHEN changed.status='failed' THEN 'error' ELSE 'success' END
		FROM changed LEFT JOIN users u ON u.id=initiated_by`,
		st.TransferID, st.Status, serverID, st.FileSize, st.BytesTransferred, st.SHA256, st.EntryType, st.Error)
	return err
}
