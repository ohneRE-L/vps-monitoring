package shared

import "time"

// MessageType defines WebSocket envelope message types between Agent, Server, and Web Client.
type MessageType string

const (
	// Agent -> Server
	MsgAgentHello     MessageType = "agent_hello"
	MsgTelemetry      MessageType = "telemetry"
	MsgTrafficResult  MessageType = "traffic_result"
	MsgCommandResult  MessageType = "command_result"
	MsgFileResult     MessageType = "file_result"
	MsgRequestBusy    MessageType = "request_busy"
	MsgP2PListenReady MessageType = "p2p_listen_ready"
	MsgP2PStatus      MessageType = "p2p_status"
	MsgP2PStatusAck   MessageType = "p2p_status_ack"
	MsgP2PStatusQuery MessageType = "p2p_status_query"

	// Server -> Agent
	MsgServerAck   MessageType = "server_ack"
	MsgGetTraffic  MessageType = "get_traffic"
	MsgExecCommand MessageType = "exec_command"
	MsgFileOp      MessageType = "file_op"
	MsgP2PListen   MessageType = "p2p_listen"
	MsgP2PSend     MessageType = "p2p_send"
	MsgP2PCancel   MessageType = "p2p_cancel"

	// Server -> Web Client
	MsgLiveTelemetry MessageType = "live_telemetry"
	MsgLiveAlert     MessageType = "live_alert"
	MsgServerStatus  MessageType = "server_status"
)

// Envelope is the unified JSON WebSocket frame.
type Envelope struct {
	Type      MessageType `json:"type"`
	RequestID string      `json:"request_id,omitempty"`
	Payload   any         `json:"payload"`
}

// Traffic is requested separately so addresses never enter general telemetry.
func TrafficWindow(period string) time.Duration {
	switch period {
	case "1m":
		return time.Minute
	case "5m":
		return 5 * time.Minute
	case "15m":
		return 15 * time.Minute
	}
	return 0
}

type TrafficDestination struct {
	IP    string `json:"ip"`
	TCP   uint64 `json:"tcp"`
	UDP   uint64 `json:"udp"`
	Other uint64 `json:"other"`
}

func (d TrafficDestination) Bytes() uint64 { return d.TCP + d.UDP + d.Other }

type TrafficSnapshot struct {
	Status         string               `json:"status"`
	Platform       string               `json:"platform,omitempty"`
	Seconds        int                  `json:"seconds"`
	TotalBytes     uint64               `json:"total_bytes"`
	RemainingBytes uint64               `json:"remaining_bytes"`
	Dropped        uint64               `json:"dropped"`
	Destinations   []TrafficDestination `json:"destinations"`
}

// AgentHello is sent upon agent WebSocket handshake.
type AgentHello struct {
	AgentUID      string `json:"agent_uid"`
	Version       string `json:"version"`
	Hostname      string `json:"hostname"`
	OSName        string `json:"os_name"`
	OSVersion     string `json:"os_version"`
	KernelVersion string `json:"kernel_version,omitempty"`
	CPUCores      int    `json:"cpu_cores"`
	MemTotalMB    int64  `json:"mem_total_mb"`
	ListenIP      string `json:"listen_ip"`
}

// DiskPartition represents usage statistics for a mounted disk partition.
type DiskPartition struct {
	FreeBytes   uint64  `json:"free_bytes"`
	Mountpoint  string  `json:"mountpoint"`
	UsedGB      float64 `json:"used_gb"`
	TotalGB     float64 `json:"total_gb"`
	UsedPercent float64 `json:"used_percent"`
}

// ProcessInfo represents a lightweight process snapshot.
type ProcessInfo struct {
	PID        int32   `json:"pid"`
	Name       string  `json:"name"`
	CPUPercent float64 `json:"cpu_percent"`
	MemMB      float64 `json:"mem_mb"`
	Status     string  `json:"status"`
}

// TelemetryPayload contains all hardware & OS metrics per Table 1.3.
type TelemetryPayload struct {
	AgentCPUPercent float64         `json:"agent_cpu_percent"`
	AgentMemMB      float64         `json:"agent_mem_mb"`
	BufferedSamples int             `json:"buffered_samples"`
	DroppedSamples  uint64          `json:"dropped_samples"`
	MemAvailableMB  float64         `json:"mem_available_mb"`
	ServerID        int             `json:"server_id,omitempty"`
	Timestamp       time.Time       `json:"timestamp"`
	CPUPercent      float64         `json:"cpu_percent"`
	PerCoreCPU      []float64       `json:"per_core_cpu,omitempty"`
	LoadAvg1        float64         `json:"load_avg_1"`
	LoadAvg5        float64         `json:"load_avg_5"`
	LoadAvg15       float64         `json:"load_avg_15"`
	MemUsedMB       float64         `json:"mem_used_mb"`
	MemTotalMB      float64         `json:"mem_total_mb"`
	MemPercent      float64         `json:"mem_percent"`
	SwapUsedMB      float64         `json:"swap_used_mb"`
	SwapTotalMB     float64         `json:"swap_total_mb"`
	DiskUsedGB      float64         `json:"disk_used_gb"`
	DiskTotalGB     float64         `json:"disk_total_gb"`
	DiskPercent     float64         `json:"disk_percent"`
	Disks           []DiskPartition `json:"disks,omitempty"`
	DisksComplete   bool            `json:"disks_complete,omitempty"`
	DiskReadMBps    float64         `json:"disk_read_mbps"`
	DiskWriteMBps   float64         `json:"disk_write_mbps"`
	NetRxMBps       float64         `json:"net_rx_mbps"`
	NetTxMBps       float64         `json:"net_tx_mbps"`
	NetRxPackets    uint64          `json:"net_rx_packets"`
	NetTxPackets    uint64          `json:"net_tx_packets"`
	ProcessCount    int             `json:"process_count"`
	UptimeSec       uint64          `json:"uptime_sec"`
	TopProcesses    []ProcessInfo   `json:"top_processes,omitempty"`
}

// ExecCommandRequest is sent from server to agent.
type ExecCommandRequest struct {
	Role       string `json:"role"`
	Confirmed  bool   `json:"confirmed,omitempty"`
	Command    string `json:"command"`
	TimeoutSec int    `json:"timeout_sec"`
}

// ExecCommandResult is returned from agent to server.
type ExecCommandResult struct {
	ExitCode   int    `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	DurationMs int64  `json:"duration_ms"`
	Error      string `json:"error,omitempty"`
}

// FileEntry represents a directory item in the file manager.
type FileEntry struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	IsDir   bool      `json:"is_dir"`
	Size    int64     `json:"size"`
	Mode    string    `json:"mode"`
	ModTime time.Time `json:"mod_time"`
}

// FileOpRequest represents a file manager operation.
type FileOpRequest struct {
	Op      string `json:"op"` // list, read, write, mkdir, delete, rename
	Path    string `json:"path"`
	NewPath string `json:"new_path,omitempty"`
	DataB64 string `json:"data_b64,omitempty"`
}

// FileOpResult represents the outcome of a file operation.
type FileOpResult struct {
	Exists  bool        `json:"exists,omitempty"`
	OK      bool        `json:"ok"`
	Entries []FileEntry `json:"entries,omitempty"`
	DataB64 string      `json:"data_b64,omitempty"`
	Error   string      `json:"error,omitempty"`
}

// P2PListenRequest instructs the target agent to open a short-lived TLS receiver.
type P2PListenRequest struct {
	Replace      bool   `json:"replace,omitempty"`
	AllowAnyPath bool   `json:"allow_any_path,omitempty"`
	TransferID   int64  `json:"transfer_id"`
	TargetPath   string `json:"target_path"`
	Token        string `json:"token"`
}

// P2PListenReady is returned by the target agent with its ephemeral port and TLS cert fingerprint.
type P2PListenReady struct {
	SupportsPreparation bool   `json:"supports_preparation,omitempty"`
	Exists              bool   `json:"exists,omitempty"`
	TransferID          int64  `json:"transfer_id"`
	ListenAddr          string `json:"listen_addr"`
	CertSHA256          string `json:"cert_sha256"`
	Error               string `json:"error,omitempty"`
}

// P2PSendRequest instructs the source agent to stream a file or directory directly to the target agent over TLS.
type P2PSendRequest struct {
	SupportsPreparation bool   `json:"supports_preparation,omitempty"`
	AllowAnyPath        bool   `json:"allow_any_path,omitempty"`
	TransferID          int64  `json:"transfer_id"`
	SourcePath          string `json:"source_path"`
	TargetAddr          string `json:"target_addr"`
	Token               string `json:"token"`
	CertSHA256          string `json:"cert_sha256"`
}

// P2PTransferRef identifies a transfer for cancellation or a read-only status query.
type P2PTransferRef struct {
	TransferID int64 `json:"transfer_id"`
}

type P2PCancelRequest = P2PTransferRef

type P2PStatusAck struct {
	TransferID int64  `json:"transfer_id"`
	Status     string `json:"status"` // Stored status, empty for an absent transfer.
	Reported   string `json:"reported,omitempty"`
	Outcome    string `json:"outcome,omitempty"` // saved, duplicate, conflict, ignored, missing
}

// P2PStatusUpdate reports progress/completion of an Agent-to-Agent transfer.
type P2PStatusUpdate struct {
	Preparing        bool   `json:"preparing,omitempty"`
	TransferID       int64  `json:"transfer_id"`
	Status           string `json:"status"` // transferring, completed, failed, cancelled (receiver only)
	EntryType        string `json:"entry_type,omitempty"`
	FileSize         int64  `json:"file_size"`
	BytesTransferred int64  `json:"bytes_transferred,omitempty"`
	SHA256           string `json:"sha256"`
	Error            string `json:"error,omitempty"`
}
