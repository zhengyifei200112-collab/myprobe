package agentgateway

import (
	"context"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	protocol "github.com/zhengyifei200112-collab/myprobe/internal/protocol/v1"
)

// Bound connection-owned buffering even when durable storage is stalled. Each
// envelope is already subject to MaxMessageBytes; overflow closes the session
// without ACK so the Agent can replay on a fresh, authenticated connection.
// Accommodate the existing Agent's 32-result reconnect burst plus control and
// report frames, without making buffering depend on storage throughput.
const socketIngressCapacity = 64

type socketIngress struct {
	envelope   protocol.Envelope
	receivedAt time.Time
}

// Receipt belongs to the server read boundary, not a client timestamp or the
// later database writer. Processing remains ordered and ACK follows commit.
func readSocketIngress(ctx context.Context, connection *websocket.Conn, cancel context.CancelFunc, frames chan<- socketIngress) {
	defer close(frames)
	defer cancel()
	for {
		readCtx, readCancel := context.WithTimeout(ctx, 75*time.Second)
		var envelope protocol.Envelope
		err := wsjson.Read(readCtx, connection, &envelope)
		receivedAt := time.Now().UTC()
		readCancel()
		if err != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case frames <- socketIngress{envelope: envelope, receivedAt: receivedAt}:
		default:
			_ = connection.CloseNow()
			return
		}
	}
}
