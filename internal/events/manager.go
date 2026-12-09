package events

import (
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin:     sameOrigin,
}

// sameOrigin blocks cross-site WebSocket hijacking: browsers send the session
// cookie with any page's WebSocket handshake, so only this host's pages may connect.
func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && strings.EqualFold(u.Host, r.Host)
}

type Event struct {
	Type    string      `json:"type"`
	Payload interface{} `json:"payload"`
}

type Manager struct {
	clients    map[*websocket.Conn]bool
	broadcast  chan Event
	register   chan *websocket.Conn
	unregister chan *websocket.Conn
	mutex      sync.Mutex
	// subscribers are called synchronously on every broadcast and must not block.
	subscribers []func(eventType string, payload interface{})
}

// writeWait bounds each write to a client: a stalled one (a suspended phone with a
// full receive window) is dropped instead of freezing every client and Broadcast.
const writeWait = 5 * time.Second

// broadcastQueue keeps events in order without blocking callers; when it is full
// an event is dropped, which pages tolerate because they also poll.
const broadcastQueue = 256

func NewManager() *Manager {
	return &Manager{
		clients:    make(map[*websocket.Conn]bool),
		broadcast:  make(chan Event, broadcastQueue),
		register:   make(chan *websocket.Conn),
		unregister: make(chan *websocket.Conn),
	}
}

func (m *Manager) Run() {
	ticker := time.NewTicker(50 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case conn := <-m.register:
			m.mutex.Lock()
			m.clients[conn] = true
			m.mutex.Unlock()
			log.Printf("New WebSocket client connected. Total: %d", len(m.clients))

		case conn := <-m.unregister:
			m.removeClient(conn)

		case event := <-m.broadcast:
			m.broadcastToAll(event)

		case <-ticker.C:
			m.pingClients()
		}
	}
}

func (m *Manager) removeClient(conn *websocket.Conn) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	if _, ok := m.clients[conn]; ok {
		delete(m.clients, conn)
		conn.Close()
		log.Printf("WebSocket client disconnected. Total: %d", len(m.clients))
	}
}

func (m *Manager) broadcastToAll(event Event) {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	message, err := json.Marshal(event)
	if err != nil {
		log.Printf("Error marshaling event: %v", err)
		return
	}

	for conn := range m.clients {
		_ = conn.SetWriteDeadline(time.Now().Add(writeWait))
		if err := conn.WriteMessage(websocket.TextMessage, message); err != nil {
			log.Printf("Error sending message to client: %v", err)
			conn.Close()
			delete(m.clients, conn)
		}
	}
}

func (m *Manager) pingClients() {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	for conn := range m.clients {
		if err := conn.WriteControl(websocket.PingMessage, []byte{}, time.Now().Add(10*time.Second)); err != nil {
			log.Printf("Ping failed: %v", err)
			conn.Close()
			delete(m.clients, conn)
		}
	}
}

func (m *Manager) ServeWS(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("Failed to upgrade ws: %v", err)
		return
	}
	m.register <- conn

	// Reading is required to notice close frames.
	go func() {
		defer func() {
			m.unregister <- conn
		}()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				break
			}
		}
	}()
}

func (m *Manager) Broadcast(eventType string, payload interface{}) {
	m.mutex.Lock()
	subs := make([]func(string, interface{}), len(m.subscribers))
	copy(subs, m.subscribers)
	m.mutex.Unlock()

	select {
	case m.broadcast <- Event{Type: eventType, Payload: payload}:
	default:
		log.Printf("WebSocket event queue full; dropped %s", eventType)
	}

	for _, fn := range subs {
		fn(eventType, payload)
	}
}

// Subscribe registers a listener called synchronously on every broadcast; it must not block.
func (m *Manager) Subscribe(fn func(eventType string, payload interface{})) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	m.subscribers = append(m.subscribers, fn)
}
