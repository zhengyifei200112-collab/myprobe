package agentgateway

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	check "github.com/zhengyifei200112-collab/myprobe/internal/protocol/networkcheck"
	v1 "github.com/zhengyifei200112-collab/myprobe/internal/protocol/v1"
	v2 "github.com/zhengyifei200112-collab/myprobe/internal/protocol/v2"
	"github.com/zhengyifei200112-collab/myprobe/internal/store"
)

// No probe is executed: the socket and SQLite writer are local, and every
// result is synthetic. Retaining this fixture preserves the failed DB as well.
func TestNetworkSocketAdmissionPrecedesQueuedStorage(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	path := filepath.Join(networkFixtureDir(t), "admission.db")
	db, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	node, token, err := db.CreateNode(ctx, store.CreateNodeParams{Name: "Synthetic ingress"})
	if err != nil {
		t.Fatal(err)
	}
	target, err := db.CreateTarget(ctx, store.CreateTargetParams{Name: "Synthetic target", Kind: v1.TaskKindPing, Host: "example.test", TimeoutMS: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.AssignTarget(ctx, node.ID, target.ID); err != nil {
		t.Fatal(err)
	}
	g := New(db, NewHub())
	g.EnableNetworkProbes(true)
	server := httptest.NewServer(http.HandlerFunc(g.WebSocketV2))
	defer server.Close()
	conn, _, err := websocket.Dial(ctx, strings.Replace(server.URL, "http", "ws", 1), &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	hello, _ := v2.NewEnvelope(v1.TypeHello, 1, v1.Hello{AgentVersion: "synthetic", OS: "linux", Architecture: "amd64", Capabilities: []string{check.Capability}})
	if err = wsjson.Write(ctx, conn, hello); err != nil {
		t.Fatal(err)
	}
	var reply v1.Envelope
	if err = wsjson.Read(ctx, conn, &reply); err != nil || reply.Type != v1.TypeWelcome {
		t.Fatal("welcome", reply.Type, err)
	}

	expires := time.Now().UTC().Add(2 * time.Second)
	for i := 0; i < 4; i++ {
		deadline := expires
		if i == 0 {
			deadline = expires.Add(time.Minute)
		}
		task := v1.Task{ID: fmt.Sprintf("synthetic-ingress-%d", i), TargetID: target.ID, Kind: target.Kind, Host: target.Host, TimeoutMS: 1000, ExpiresAt: deadline}
		if err = g.SendTask(ctx, node.ID, task); err != nil {
			t.Fatal(err)
		}
		if err = wsjson.Read(ctx, conn, &reply); err != nil || reply.Type != v2.TypeNetworkTask {
			t.Fatal("dispatch", reply.Type, err)
		}
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	writer, err := raw.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err = writer.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	defer writer.ExecContext(context.Background(), "ROLLBACK")
	writeResult := func(i int) {
		t.Helper()
		rtt := 10.0
		result := check.Result{TaskID: fmt.Sprintf("synthetic-ingress-%d", i), TargetID: target.ID, Kind: target.Kind, Outcome: check.Success, AddressFamily: check.FamilyIPv6, RTTMS: &rtt, Packets: &check.PacketCounts{Sent: 1, Received: 1}, CompletedAt: time.Now().UTC()}
		frame, _ := v2.NewEnvelope(v2.TypeNetworkResult, uint64(10+i), result)
		if err := wsjson.Write(ctx, conn, frame); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		writeResult(i)
	}
	if !time.Now().Before(expires.Add(-time.Second)) {
		t.Fatal("fixture preparation exhausted the pre-expiry arrival window")
	}
	// The first result cannot commit or ACK before this owned writer releases.
	time.Sleep(time.Until(expires.Add(100 * time.Millisecond)))
	var count int
	if err = raw.QueryRowContext(ctx, "SELECT COUNT(*) FROM latency_samples").Scan(&count); err != nil || count != 0 {
		t.Fatal("result committed through a held writer", count, err)
	}
	if _, err = writer.ExecContext(ctx, "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err = wsjson.Read(ctx, conn, &reply); err != nil {
			t.Fatal(err)
		}
		if reply.Type != v1.TypeAcknowledged || reply.Sequence != uint64(10+i) {
			t.Fatalf("pre-expiry frame %d lost admission while waiting for preceding storage: type=%s seq=%d payload=%s", i, reply.Type, reply.Sequence, reply.Payload)
		}
	}
	if err = raw.QueryRowContext(ctx, "SELECT COUNT(*) FROM latency_samples").Scan(&count); err != nil || count != 3 {
		t.Fatal("durable samples", count, err)
	}
	var received int64
	if err = raw.QueryRowContext(ctx, "SELECT received_at_ns FROM network_probe_tasks WHERE id='synthetic-ingress-2'").Scan(&received); err != nil || received > expires.UnixNano() {
		t.Fatal("stored admission is not the server receipt before expiry", received, err)
	}
	// A newly arriving result after its lease expired must still be rejected.
	writeResult(3)
	if err = wsjson.Read(ctx, conn, &reply); err != nil || reply.Type != v1.TypeError {
		t.Fatal("late result admitted", reply.Type, err)
	}
	if err = raw.QueryRowContext(ctx, "SELECT COUNT(*) FROM latency_samples").Scan(&count); err != nil || count != 3 {
		t.Fatal("late result changed samples", count, err)
	}
}
