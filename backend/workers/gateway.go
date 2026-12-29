package workers

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Use a separate key for stored credentials. The API only returns a flag
// indicating whether a token is configured.
func gatewayCipher(secret string) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, "InfraPulse/gateway/v1", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (g *GatewayConfig) Load(ctx context.Context, pool *pgxpool.Pool, secret string) error {
	var encrypted []byte
	var chat, host, email string
	err := pool.QueryRow(ctx, `SELECT telegram_token,telegram_chat_id,smtp_host,alert_email FROM gateway_settings WHERE singleton`).Scan(&encrypted, &chat, &host, &email)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	enc, err := gatewayCipher(secret)
	if err != nil {
		return err
	}
	token, err := enc.Open(nil, nil, encrypted, nil)
	if err != nil {
		return errors.New("cannot decrypt gateway settings with the current JWT_SECRET")
	}
	g.Update(string(token), chat, host, email)
	return nil
}

func (g *GatewayConfig) Save(ctx context.Context, pool *pgxpool.Pool, secret, token, chat, host, email string, clear bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if clear {
		token = ""
	} else if token == "" {
		token = g.TelegramBotToken
	}
	if pool != nil {
		enc, err := gatewayCipher(secret)
		if err != nil {
			return err
		}
		encrypted := enc.Seal(nil, nil, []byte(token), nil)
		_, err = pool.Exec(ctx, `INSERT INTO gateway_settings(singleton,telegram_token,telegram_chat_id,smtp_host,alert_email)
		VALUES(true,$1,$2,$3,$4) ON CONFLICT(singleton) DO UPDATE SET telegram_token=excluded.telegram_token,
		telegram_chat_id=excluded.telegram_chat_id,smtp_host=excluded.smtp_host,alert_email=excluded.alert_email`, encrypted, chat, host, email)
		if err != nil {
			return err
		}
	}
	g.TelegramBotToken, g.TelegramChatID, g.SMTPHost, g.AlertEmail = token, chat, host, email
	return nil
}
