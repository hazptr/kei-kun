package discordtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/gateway"
	"github.com/gorilla/websocket"
)

// Gateway is Discord's gateway over a real websocket: Hello, then READY to an identify, RESUMED to
// a resume and an acknowledgement to a heartbeat. The client needs gateway.CompressionNone.
type Gateway struct {
	URL string // ws://
	// Reply answers in place of the gateway when it returns true: with the messages, or none, op of
	// connection conn (from 1), OpHello being its start. Set it before the client connects.
	Reply func(conn int64, op gateway.Opcode) ([]string, bool)

	got   chan command
	drop  chan int // a close code
	conns atomic.Int64
}

// OpHello stands for a new connection in Gateway.Reply.
const OpHello gateway.Opcode = -1

// Messages of the gateway's for a Reply.
const (
	GatewayHello     = `{"op":10,"d":{"heartbeat_interval":45000}}`
	GatewayReconnect = `{"op":7,"d":null}`
	GatewayResumed   = `{"op":0,"t":"RESUMED","s":2,"d":{}}`
)

type command struct {
	Op gateway.Opcode  `json:"op"`
	D  json.RawMessage `json:"d"`
}

// NewGateway starts a gateway that ends with the test.
func NewGateway(tb testing.TB) *Gateway {
	tb.Helper()
	g := &Gateway{got: make(chan command, 100), drop: make(chan int)}
	srv := httptest.NewServer(http.HandlerFunc(g.serve))
	tb.Cleanup(srv.Close)
	g.URL = "ws" + strings.TrimPrefix(srv.URL, "http")
	return g
}

func (g *Gateway) serve(w http.ResponseWriter, r *http.Request) {
	up := websocket.Upgrader{}
	conn, err := up.Upgrade(w, r, nil)
	if err != nil {
		return // answered by Upgrade; the client's Open fails
	}
	defer func() { _ = conn.Close() }() // test server
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case code := <-g.drop:
			// The client closes too, which ends the read below.
			_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, ""), time.Now().Add(time.Second))
		case <-done:
		}
	}()
	n, op := g.conns.Add(1), OpHello
	for {
		for _, msg := range g.answer(n, op) {
			if conn.WriteMessage(websocket.TextMessage, []byte(msg)) != nil {
				return
			}
		}
		var c command
		if conn.ReadJSON(&c) != nil {
			return
		}
		op = c.Op
		if op != gateway.OpcodeHeartbeat {
			select {
			case g.got <- c:
			default: // the test doesn't read them
			}
		}
	}
}

func (g *Gateway) answer(conn int64, op gateway.Opcode) []string {
	if g.Reply != nil {
		if msgs, ok := g.Reply(conn, op); ok {
			return msgs
		}
	}
	switch op {
	case OpHello:
		return []string{GatewayHello}
	case gateway.OpcodeHeartbeat:
		return []string{`{"op":11}`}
	case gateway.OpcodeIdentify:
		return []string{`{"op":0,"t":"READY","s":1,"d":{"v":10,"session_id":"s","resume_gateway_url":"` + g.URL + `",` +
			`"user":{"id":"1","username":"bot"},"guilds":[],"application":{"id":"1","flags":0}}}`}
	case gateway.OpcodeResume:
		return []string{GatewayResumed}
	default:
		return nil
	}
}

// Connections is how many the client has made.
func (g *Gateway) Connections() int64 { return g.conns.Load() }

// Next is the data of the client's next command but heartbeats, which must be op.
func (g *Gateway) Next(tb testing.TB, op gateway.Opcode) json.RawMessage {
	tb.Helper()
	select {
	case c := <-g.got:
		if c.Op != op {
			tb.Fatalf("got op %d %s, want op %d", c.Op, c.D, op)
		}
		return c.D
	case <-time.After(30 * time.Second):
		tb.Fatalf("no op %d", op)
	}
	return nil
}

// Drop closes the open connection with code: the client resumes, or identifies again after one
// like 4007.
func (g *Gateway) Drop(code int) { g.drop <- code }
