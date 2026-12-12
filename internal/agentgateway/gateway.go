package agentgateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/zhengyifei200112-collab/myprobe/internal/protocol/httpcheck"
	"github.com/zhengyifei200112-collab/myprobe/internal/protocol/networkcheck"
	protocol "github.com/zhengyifei200112-collab/myprobe/internal/protocol/v1"
	protocolv2 "github.com/zhengyifei200112-collab/myprobe/internal/protocol/v2"
	"github.com/zhengyifei200112-collab/myprobe/internal/store"
)

type Gateway struct {
	networkEnabled atomic.Bool
	httpEnabled    atomic.Bool
	store          *store.Store
	hub            *Hub
	sessionsMu     sync.RWMutex
	sessions       map[string]*agentSession
	registrationMu sync.Mutex
	pendingMu      sync.Mutex
	pending        map[string]pendingTask
	trustedProxies []netip.Prefix
}

func (g *Gateway) SetTrustedProxies(values []string) {
	prefixes := make([]netip.Prefix, 0, len(values))
	for _, value := range values {
		if address, err := netip.ParseAddr(value); err == nil {
			prefixes = append(prefixes, netip.PrefixFrom(address, address.BitLen()))
			continue
		}
		if prefix, err := netip.ParsePrefix(value); err == nil {
			prefixes = append(prefixes, prefix)
		}
	}
	g.trustedProxies = prefixes
}

func New(database *store.Store, hub *Hub) *Gateway {
	return &Gateway{store: database, hub: hub, sessions: make(map[string]*agentSession), pending: make(map[string]pendingTask)}
}

var ErrAgentOffline = errors.New("agent is offline")
var ErrNetworkUnavailable = errors.New("network execution is unavailable on this session")

type agentSession struct {
	networkAllowed bool
	configAllowed  bool
	epoch          string
	configMu       sync.Mutex
	configRevision int64
	httpAllowed    bool
	httpMu         sync.Mutex
	httpPending    map[string]time.Time
	version        int
	connection     *websocket.Conn
	writeMu        sync.Mutex
}

func (s *agentSession) write(ctx context.Context, envelope protocol.Envelope) error {
	if err := s.lockWriter(ctx); err != nil {
		return err
	}
	defer s.writeMu.Unlock()
	// Cancellation can race with acquiring the lock. Do not pass a stale queued
	// operation to the socket: the websocket writer can close it on cancellation.
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.version == protocolv2.Version {
		envelope.Version = protocolv2.Version
	}
	return wsjson.Write(ctx, s.connection, envelope)
}

func (s *agentSession) lockWriter(ctx context.Context) error {
	return lockSessionMutex(ctx, &s.writeMu)
}

// Wait without pinning an expired operation behind another session operation.
// Keep normal mutex ownership and recheck cancellation after every acquisition.
func lockSessionMutex(ctx context.Context, mutex *sync.Mutex) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	acquire := func() (bool, error) {
		if !mutex.TryLock() {
			return false, nil
		}
		if err := ctx.Err(); err != nil {
			mutex.Unlock()
			return true, err
		}
		return true, nil
	}
	if acquired, err := acquire(); acquired {
		return err
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if acquired, err := acquire(); acquired {
				return err
			}
		}
	}
}

type pendingTask struct {
	nodeID   string
	targetID string
	kind     string
	expires  time.Time
}

func (g *Gateway) HTTPReport(w http.ResponseWriter, r *http.Request) {
	node, ok := g.authenticate(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, protocol.MaxMessageBytes)
	defer r.Body.Close()
	var envelope protocol.Envelope
	if err := json.NewDecoder(r.Body).Decode(&envelope); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON envelope"})
		return
	}
	if err := envelope.Validate(time.Now().UTC()); err != nil || envelope.Type != protocol.TypeReport {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid report envelope"})
		return
	}
	report, err := protocol.DecodePayload[protocol.Report](envelope)
	if err != nil || report.Validate() != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid report payload"})
		return
	}
	report.PublicIP = g.clientIP(r)
	if err := g.persistAndPublishWithIngress(r.Context(), node, report, "http", protocol.Version); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to store report"})
		return
	}
	writeJSON(w, http.StatusOK, protocol.Acknowledgement{Sequence: envelope.Sequence, Config: &protocol.Config{CollectionSeconds: node.CollectionSeconds, ReportSeconds: node.ReportSeconds}})
}

func (g *Gateway) HTTPHello(w http.ResponseWriter, r *http.Request) {
	node, ok := g.authenticate(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, protocol.MaxMessageBytes)
	defer r.Body.Close()
	var envelope protocol.Envelope
	if err := json.NewDecoder(r.Body).Decode(&envelope); err != nil || envelope.Validate(time.Now().UTC()) != nil || envelope.Type != protocol.TypeHello {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid hello envelope"})
		return
	}
	hello, err := protocol.DecodePayload[protocol.Hello](envelope)
	if err != nil || hello.Validate() != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid hello payload"})
		return
	}
	if err := g.store.SaveAgentMetadata(r.Context(), node.ID, hello); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to store agent metadata"})
		return
	}
	g.publishNode(r.Context(), node.ID)
	writeJSON(w, http.StatusOK, protocol.Acknowledgement{Sequence: envelope.Sequence, Config: &protocol.Config{CollectionSeconds: node.CollectionSeconds, ReportSeconds: node.ReportSeconds}})
}

func (g *Gateway) WebSocket(w http.ResponseWriter, r *http.Request) {
	g.webSocketVersion(w, r, protocol.Version)
}

func (g *Gateway) WebSocketV2(w http.ResponseWriter, r *http.Request) {
	g.webSocketVersion(w, r, protocolv2.Version)
}

func validateSocketEnvelope(envelope protocol.Envelope, version int, now time.Time) error {
	if version == protocolv2.Version {
		return protocolv2.Envelope(envelope).Validate(now)
	}
	return envelope.Validate(now)
}

func (g *Gateway) webSocketVersion(w http.ResponseWriter, r *http.Request, version int) {
	node, ok := g.authenticate(w, r)
	if !ok {
		return
	}
	connection, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: false,
		CompressionMode:    websocket.CompressionDisabled,
	})
	if err != nil {
		return
	}
	defer connection.Close(websocket.StatusNormalClosure, "connection closed")
	connection.SetReadLimit(protocol.MaxMessageBytes)

	ctx := r.Context()
	sourceIP := g.clientIP(r)
	firstCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	var first protocol.Envelope
	err = wsjson.Read(firstCtx, connection, &first)
	cancel()
	if err != nil || validateSocketEnvelope(first, version, time.Now().UTC()) != nil || first.Type != protocol.TypeHello {
		_ = connection.Close(websocket.StatusPolicyViolation, "hello required")
		return
	}
	hello, err := protocol.DecodePayload[protocol.Hello](first)
	if err != nil || hello.Validate() != nil {
		_ = connection.Close(websocket.StatusPolicyViolation, "invalid hello")
		return
	}
	if err := g.store.SaveAgentMetadata(ctx, node.ID, hello); err != nil {
		_ = connection.Close(websocket.StatusInternalError, "metadata storage failed")
		return
	}
	welcome, _ := protocol.NewEnvelope(protocol.TypeWelcome, 0, protocol.Welcome{
		ConnectionID: fmt.Sprintf("%s-%d", node.ID, time.Now().UnixNano()),
		ServerTime:   time.Now().UTC(),
		Config: protocol.Config{
			CollectionSeconds: node.CollectionSeconds,
			ReportSeconds:     node.ReportSeconds,
		},
	})
	var capabilities []string
	if version == protocolv2.Version {
		payload, _ := protocol.DecodePayload[protocol.Welcome](welcome)
		offered := []string{protocolv2.ConfigurationCapability}
		if g.networkEnabled.Load() {
			offered = append(offered, networkcheck.Capability)
		}
		if g.httpEnabled.Load() {
			offered = append(offered, httpcheck.Capability)
		}
		capabilities = protocolv2.NegotiateCapabilities(hello.Capabilities, offered)
		welcome.Payload, _ = json.Marshal(protocolv2.Welcome{Welcome: payload, Capabilities: capabilities})
		welcome.Version = protocolv2.Version
	}
	session := &agentSession{connection: connection, version: version, httpAllowed: protocolv2.AllowsHTTP(capabilities), httpPending: make(map[string]time.Time)}
	session.networkAllowed = version == protocolv2.Version && protocolv2.AllowsNetwork(capabilities)
	session.configAllowed = version == protocolv2.Version && protocolv2.AllowsConfiguration(capabilities)
	// Publish the session while holding its writer lock. A scheduler can discover
	// it immediately, but its first task cannot overtake the welcome frame.
	session.writeMu.Lock()
	runtimeConfig, registrationErr := g.registerRuntimeSession(ctx, node.ID, session)
	if registrationErr != nil {
		session.writeMu.Unlock()
		_ = connection.Close(websocket.StatusInternalError, "runtime evidence unavailable")
		return
	}
	if runtimeConfig != nil {
		payload, _ := protocol.DecodePayload[protocolv2.Welcome](welcome)
		payload.RuntimeConfig = runtimeConfig
		welcome.Payload, _ = json.Marshal(payload)
	}
	err = wsjson.Write(ctx, connection, welcome)
	session.writeMu.Unlock()
	if runtimeConfig != nil {
		_ = g.store.CompleteSamplingDispatch(ctx, node.ID, session.epoch, runtimeConfig.Nonce, err == nil, time.Now().UTC())
	}
	if err != nil {
		g.unregister(node.ID, session)
		return
	}
	sessionCtx, stopSession := context.WithCancel(ctx)
	defer stopSession()
	go g.refreshSamplingConfiguration(sessionCtx, node.ID, session)
	defer g.unregister(node.ID, session)
	frames := make(chan socketIngress, socketIngressCapacity)
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		readSocketIngress(sessionCtx, connection, stopSession, frames)
	}()
	defer func() {
		stopSession()
		_ = connection.CloseNow()
		<-readerDone
	}()
	ctx = sessionCtx

	for {
		var incoming socketIngress
		select {
		case <-ctx.Done():
			return
		case frame, ok := <-frames:
			if !ok || ctx.Err() != nil {
				return
			}
			incoming = frame
		}
		envelope := incoming.envelope
		if err := validateSocketEnvelope(envelope, version, incoming.receivedAt); err != nil {
			g.writeProtocolError(ctx, session, "invalid_envelope", err.Error())
			continue
		}
		if envelope.Type == protocol.TypeReport || envelope.Type == protocol.TypeHeartbeat {
			settings, err := g.store.AgentConfig(ctx, node.ID)
			if err != nil {
				return
			}
			if settings.CollectionSeconds != node.CollectionSeconds || settings.ReportSeconds != node.ReportSeconds {
				update, _ := protocol.NewEnvelope(protocol.TypeConfiguration, 0, settings)
				if err := session.write(ctx, update); err != nil {
					return
				}
				node.CollectionSeconds = settings.CollectionSeconds
				node.ReportSeconds = settings.ReportSeconds
			}
		}
		switch envelope.Type {
		case protocolv2.TypeConfigurationApplied:
			applied, decodeErr := protocol.DecodePayload[protocolv2.ConfigurationApplied](envelope)
			if decodeErr != nil || !session.configAllowed || !g.isCurrentSession(node.ID, session) || g.store.AcknowledgeSamplingConfiguration(ctx, node.ID, session.epoch, applied, time.Now().UTC()) != nil {
				g.writeProtocolError(ctx, session, "configuration_ack_rejected", "configuration acknowledgement rejected")
				continue
			}
			ack, _ := protocol.NewEnvelope(protocol.TypeAcknowledged, envelope.Sequence, protocol.Acknowledgement{Sequence: envelope.Sequence})
			if session.write(ctx, ack) != nil {
				return
			}
		case protocolv2.TypeHTTPResult:
			result, err := protocol.DecodePayload[httpcheck.Result](envelope)
			if err != nil || !session.httpAllowed || !g.httpEnabled.Load() {
				g.writeProtocolError(ctx, session, "invalid_result", "HTTP result rejected")
				continue
			}
			if err := g.saveHTTPResult(ctx, session, node.ID, result); err != nil {
				g.writeProtocolError(ctx, session, "invalid_result", "HTTP result rejected")
				continue
			}
			ack, _ := protocol.NewEnvelope(protocol.TypeAcknowledged, envelope.Sequence, protocol.Acknowledgement{Sequence: envelope.Sequence})
			if err := session.write(ctx, ack); err != nil {
				return
			}
		case protocol.TypeReport:
			report, err := protocol.DecodePayload[protocol.Report](envelope)
			if err != nil || report.Validate() != nil {
				g.writeProtocolError(ctx, session, "invalid_report", "report validation failed")
				continue
			}
			report.PublicIP = sourceIP
			if err := g.persistAndPublishWithIngress(ctx, node, report, "websocket", version); err != nil {
				g.writeProtocolError(ctx, session, "storage_error", "report could not be stored")
				continue
			}
			ack, _ := protocol.NewEnvelope(protocol.TypeAcknowledged, envelope.Sequence, protocol.Acknowledgement{Sequence: envelope.Sequence})
			if err := session.write(ctx, ack); err != nil {
				return
			}
		case protocol.TypeHeartbeat:
			if err := g.recordHeartbeat(ctx, node.ID, session); err != nil {
				g.writeProtocolError(ctx, session, "contact_rejected", "heartbeat contact could not be stored for this connection")
				if errors.Is(err, store.ErrConfigurationSuperseded) {
					return
				}
				continue
			}
			g.publishNode(ctx, node.ID)
			ack, _ := protocol.NewEnvelope(protocol.TypeAcknowledged, envelope.Sequence, protocol.Acknowledgement{Sequence: envelope.Sequence})
			if err := session.write(ctx, ack); err != nil {
				return
			}
		case protocolv2.TypeNetworkResult:
			result, err := networkcheck.DecodeResult(envelope.Payload, incoming.receivedAt)
			if err != nil || !session.networkAllowed {
				g.writeProtocolError(ctx, session, "invalid_result", "network result was not negotiated or is invalid")
				continue
			}
			inserted, err := g.saveNetworkProbeResultAt(ctx, session, node.ID, result, incoming.receivedAt)
			if err != nil {
				if errors.Is(err, store.ErrNetworkTaskRejected) || errors.Is(err, ErrNetworkUnavailable) {
					g.writeProtocolError(ctx, session, "invalid_result", "network result does not match an active task")
				} else {
					g.writeProtocolError(ctx, session, "storage_error", "network result could not be stored")
				}
				continue
			}
			g.pendingMu.Lock()
			delete(g.pending, result.TaskID)
			g.pendingMu.Unlock()
			if inserted {
				g.publishNode(ctx, node.ID)
			}
			ack, _ := protocol.NewEnvelope(protocol.TypeAcknowledged, envelope.Sequence, protocol.Acknowledgement{Sequence: envelope.Sequence})
			if err = session.write(ctx, ack); err != nil {
				return
			}
		case protocol.TypePingResult, protocol.TypeTCPingResult:
			result, err := protocol.DecodePayload[protocol.LatencyResult](envelope)
			kind := protocol.TaskKindPing
			if envelope.Type == protocol.TypeTCPingResult {
				kind = protocol.TaskKindTCPing
			}
			if err != nil || result.Validate(time.Now().UTC()) != nil {
				g.writeProtocolError(ctx, session, "invalid_result", "latency result does not match an active task")
				continue
			}
			inserted, err := g.store.AcceptNetworkResult(ctx, node.ID, kind, result, time.Now().UTC())
			if err != nil {
				if errors.Is(err, store.ErrNetworkTaskRejected) {
					g.writeProtocolError(ctx, session, "invalid_result", "latency result does not match an active task")
				} else {
					g.writeProtocolError(ctx, session, "storage_error", "latency result could not be stored")
				}
				continue
			}
			g.pendingMu.Lock()
			delete(g.pending, result.TaskID)
			g.pendingMu.Unlock()
			if inserted {
				g.publishNode(ctx, node.ID)
			}
			ack, _ := protocol.NewEnvelope(protocol.TypeAcknowledged, envelope.Sequence, protocol.Acknowledgement{Sequence: envelope.Sequence})
			if err := session.write(ctx, ack); err != nil {
				return
			}
		default:
			g.writeProtocolError(ctx, session, "unsupported_type", envelope.Type)
		}
	}
}

func (g *Gateway) persistAndPublish(ctx context.Context, node store.Node, report protocol.Report) error {
	if err := g.store.SaveReport(ctx, node.ID, report); err != nil {
		return err
	}
	g.publishNode(ctx, node.ID)
	return nil
}

func (g *Gateway) persistAndPublishWithIngress(ctx context.Context, node store.Node, report protocol.Report, transport string, version int) error {
	if err := g.store.SaveReportWithIngress(ctx, node.ID, report, transport, version); err != nil {
		return err
	}
	g.publishNode(ctx, node.ID)
	return nil
}

func (g *Gateway) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	remote, err := netip.ParseAddr(host)
	if err != nil || !g.isTrustedProxy(remote) {
		return host
	}
	chain := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
	for index := len(chain) - 1; index >= 0; index-- {
		candidate, err := netip.ParseAddr(strings.TrimSpace(chain[index]))
		if err == nil && !g.isTrustedProxy(candidate) {
			return candidate.String()
		}
	}
	if candidate, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("X-Real-IP"))); err == nil {
		return candidate.String()
	}
	return host
}

func (g *Gateway) isTrustedProxy(address netip.Addr) bool {
	for _, prefix := range g.trustedProxies {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}

func (g *Gateway) publishNode(ctx context.Context, nodeID string) {
	revision := g.hub.Revision()
	items, err := g.store.ListPublicNodes(ctx, time.Now().UTC())
	if err != nil {
		return
	}
	for _, item := range items {
		if item.Node.ID == nodeID {
			g.hub.Publish(revision, Event{Type: "node_metrics", Node: item})
			break
		}
	}
}

func (g *Gateway) authenticate(w http.ResponseWriter, r *http.Request) (store.Node, bool) {
	authorization := r.Header.Get("Authorization")
	if !strings.HasPrefix(authorization, "Bearer ") {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "bearer token required"})
		return store.Node{}, false
	}
	token := strings.TrimSpace(strings.TrimPrefix(authorization, "Bearer "))
	node, err := g.store.AuthenticateAgent(r.Context(), token)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid agent token"})
		return store.Node{}, false
	}
	return node, true
}

func (g *Gateway) writeProtocolError(ctx context.Context, session *agentSession, code, message string) {
	envelope, err := protocol.NewEnvelope(protocol.TypeError, 0, protocol.ProtocolError{Code: code, Message: message})
	if err == nil {
		_ = session.write(ctx, envelope)
	}
}

func (g *Gateway) SendTask(ctx context.Context, nodeID string, task protocol.Task) error {
	if err := task.Validate(time.Now().UTC()); err != nil {
		return err
	}
	g.sessionsMu.RLock()
	session := g.sessions[nodeID]
	g.sessionsMu.RUnlock()
	if session == nil {
		return ErrAgentOffline
	}
	persisted, err := g.store.RecordManualNetworkTask(ctx, nodeID, task, time.Now().UTC())
	if err != nil {
		return err
	}
	return g.sendNetworkTask(ctx, session, persisted)
}

// DispatchNetwork resolves and claims the immutable epoch in the Store. No
// process-local scheduler state authorizes a result or replays an old slot.
func (g *Gateway) DispatchNetwork(ctx context.Context, epochID string, slot time.Time) error {
	claimCtx, cancel := context.WithDeadline(ctx, slot.Add(5*time.Second))
	task, err := g.store.ClaimNetworkTask(claimCtx, epochID, slot, time.Now().UTC())
	cancel()
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return store.ErrNetworkTaskRejected
		}
		return err
	}
	g.sessionsMu.RLock()
	session := g.sessions[task.NodeID]
	g.sessionsMu.RUnlock()
	if session == nil {
		if err := g.store.FinishNetworkDispatch(ctx, task, "offline", time.Now().UTC()); err != nil {
			return err
		}
		return ErrAgentOffline
	}
	return g.sendNetworkTask(ctx, session, task)
}

func (g *Gateway) sendNetworkTask(ctx context.Context, session *agentSession, task store.NetworkTask) error {
	if !session.networkAllowed && (task.AddressFamily != "" && task.AddressFamily != networkcheck.FamilyAuto || task.PacketCount > 1) {
		if err := g.store.RecordUnsupportedNetworkDispatch(ctx, task, time.Now().UTC()); err != nil {
			return err
		}
		return store.ErrNetworkTaskRejected
	}
	envelope, err := protocol.NewEnvelope(protocol.TypeTask, 0, task.Task)
	if session.networkAllowed {
		probe := task.ProbeTask()
		if probe.Validate(time.Now().UTC()) != nil {
			return store.ErrNetworkTaskRejected
		}
		if err := g.store.RequireNetworkEvidence(ctx, task, session.epoch); err != nil {
			return err
		}
		wire, wireErr := protocolv2.NewEnvelope(protocolv2.TypeNetworkTask, 0, probe)
		envelope, err = protocol.Envelope(wire), wireErr
	}
	if err != nil {
		return err
	}
	g.pendingMu.Lock()
	for id, pending := range g.pending {
		if pending.expires.Before(time.Now().UTC()) {
			delete(g.pending, id)
		}
	}
	g.pending[task.Task.ID] = pendingTask{nodeID: task.NodeID, targetID: task.Task.TargetID, kind: task.Task.Kind, expires: task.Task.ExpiresAt}
	g.pendingMu.Unlock()
	writeCtx, cancel := context.WithDeadline(ctx, task.DispatchUntil)
	err = session.write(writeCtx, envelope)
	cancel()
	if err != nil {
		g.pendingMu.Lock()
		delete(g.pending, task.Task.ID)
		g.pendingMu.Unlock()
		// Use the owning run context for bookkeeping after the write deadline.
		if recordErr := g.store.FinishNetworkDispatch(ctx, task, "write_error", time.Now().UTC()); recordErr != nil {
			return recordErr
		}
		return err
	}
	return g.store.FinishNetworkDispatch(ctx, task, "", time.Now().UTC())
}

func (g *Gateway) register(nodeID string, session *agentSession) {
	g.registrationMu.Lock()
	g.sessionsMu.Lock()
	previous := g.sessions[nodeID]
	g.sessions[nodeID] = session
	g.sessionsMu.Unlock()
	g.registrationMu.Unlock()
	if previous != nil && previous != session {
		_ = previous.connection.Close(websocket.StatusPolicyViolation, "replaced by a newer connection")
	}
}

func (g *Gateway) unregister(nodeID string, expected *agentSession) {
	g.registrationMu.Lock()
	defer g.registrationMu.Unlock()
	g.sessionsMu.Lock()
	if g.sessions[nodeID] == expected {
		delete(g.sessions, nodeID)
	}
	g.sessionsMu.Unlock()
}

func (g *Gateway) recordHeartbeat(ctx context.Context, nodeID string, session *agentSession) error {
	g.registrationMu.Lock()
	defer g.registrationMu.Unlock()
	if !g.isCurrentSession(nodeID, session) {
		return store.ErrConfigurationSuperseded
	}
	operationCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return g.store.RecordAgentHeartbeat(operationCtx, nodeID, session.epoch, time.Now().UTC())
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func IsNormalClose(err error) bool {
	return errors.Is(err, context.Canceled) || websocket.CloseStatus(err) == websocket.StatusNormalClosure
}
