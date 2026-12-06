// Package push delivers Web Push notifications to browsers (including an
// iPhone home-screen web app) that subscribed from the ArrGo dashboard.
package push

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"time"

	"github.com/SherClockHolmes/webpush-go"
	"github.com/go-chi/chi/v5"
)

// Subscriber is the VAPID "sub" contact. webpush-go prefixes anything that is
// not an https URL with "mailto:", so a "mailto:" value became
// "mailto:mailto:..." and Apple rejected every push with 403. The project URL
// is a valid contact that leaks no personal address.
const subscriber = "https://github.com/theoneandonlyenx/arrgo"

// Message is what the service worker shows. Tag collapses repeats of the same
// event into one notification; URL is the dashboard hash route to open.
type Message struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
	Tag   string `json:"tag,omitempty"`
}

type Service struct {
	db         *sql.DB
	publicKey  string
	privateKey string
	client     *http.Client
	// endpointOK lets tests accept a local endpoint; production only allows https.
	endpointOK func(string) bool
}

// NewService loads the VAPID key pair, creating it on first use. The pair must
// stay stable or every existing subscription would stop working.
func NewService(db *sql.DB) (*Service, error) {
	s := &Service{db: db, client: &http.Client{Timeout: 15 * time.Second}, endpointOK: func(e string) bool { return len(e) > 8 && e[:8] == "https://" }}
	err := db.QueryRow(`SELECT public_key, private_key FROM push_vapid WHERE id = 1`).Scan(&s.publicKey, &s.privateKey)
	if err == sql.ErrNoRows {
		priv, pub, genErr := webpush.GenerateVAPIDKeys()
		if genErr != nil {
			return nil, fmt.Errorf("generate vapid keys: %w", genErr)
		}
		// OR IGNORE + re-read keeps two racing starters on the same pair.
		if _, err = db.Exec(`INSERT OR IGNORE INTO push_vapid (id, public_key, private_key) VALUES (1, ?, ?)`, pub, priv); err == nil {
			err = db.QueryRow(`SELECT public_key, private_key FROM push_vapid WHERE id = 1`).Scan(&s.publicKey, &s.privateKey)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("load vapid keys: %w", err)
	}
	return s, nil
}

type subscription struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

func (s *Service) save(sub subscription) error {
	_, err := s.db.Exec(`INSERT INTO push_subscriptions (endpoint, p256dh, auth) VALUES (?, ?, ?)
		ON CONFLICT(endpoint) DO UPDATE SET p256dh = excluded.p256dh, auth = excluded.auth`,
		sub.Endpoint, sub.Keys.P256dh, sub.Keys.Auth)
	return err
}

func (s *Service) remove(endpoint string) {
	if _, err := s.db.Exec(`DELETE FROM push_subscriptions WHERE endpoint = ?`, endpoint); err != nil {
		log.Printf("push: remove subscription: %v", err)
	}
}

// Send delivers msg to every subscribed device and returns how many accepted
// it. Subscriptions the push service reports gone (404/410) are deleted.
func (s *Service) Send(ctx context.Context, msg Message) int {
	rows, err := s.db.Query(`SELECT endpoint, p256dh, auth FROM push_subscriptions`)
	if err != nil {
		log.Printf("push: list subscriptions: %v", err)
		return 0
	}
	var subs []subscription
	for rows.Next() {
		var sub subscription
		if err := rows.Scan(&sub.Endpoint, &sub.Keys.P256dh, &sub.Keys.Auth); err == nil {
			subs = append(subs, sub)
		}
	}
	_ = rows.Close()

	body, _ := json.Marshal(msg)
	sent := 0
	for _, sub := range subs {
		resp, err := webpush.SendNotificationWithContext(ctx, body, &webpush.Subscription{
			Endpoint: sub.Endpoint, Keys: webpush.Keys{P256dh: sub.Keys.P256dh, Auth: sub.Keys.Auth},
		}, &webpush.Options{HTTPClient: s.client, Subscriber: subscriber, VAPIDPublicKey: s.publicKey, VAPIDPrivateKey: s.privateKey, TTL: 24 * 3600, Urgency: webpush.UrgencyHigh})
		if err != nil {
			log.Printf("push: send: %v", withoutEndpoint(err))
			continue
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
			s.remove(sub.Endpoint)
		case resp.StatusCode >= 200 && resp.StatusCode < 300:
			sent++
		default:
			log.Printf("push: service returned %s", resp.Status)
		}
	}
	return sent
}

// SendAsync fires and forgets; callers sit on event paths that must not wait
// on a push service.
func (s *Service) SendAsync(msg Message) {
	go s.Send(context.Background(), msg)
}

// PushImported satisfies notifications.Pusher.
func (s *Service) PushImported(title, body, url, tag string) {
	s.SendAsync(Message{Title: title, Body: body, URL: url, Tag: tag})
}

// NotifyAttention alerts phones that a title needs the operator.
func (s *Service) NotifyAttention(id int64, title string) {
	s.SendAsync(Message{Title: title + " needs you", Body: "It could not finish on its own. Tap to take a look.", URL: "#activity", Tag: fmt.Sprintf("attention-%d", id)})
}

// RegisterRoutes mounts the session-protected subscription API.
func (s *Service) RegisterRoutes(r chi.Router) {
	r.Get("/key", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]string{"publicKey": s.publicKey})
	})
	r.Post("/subscribe", func(w http.ResponseWriter, req *http.Request) {
		var sub subscription
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 8<<10)).Decode(&sub); err != nil ||
			!s.endpointOK(sub.Endpoint) || sub.Keys.P256dh == "" || sub.Keys.Auth == "" {
			http.Error(w, "invalid subscription", http.StatusBadRequest)
			return
		}
		if err := s.save(sub); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	r.Post("/unsubscribe", func(w http.ResponseWriter, req *http.Request) {
		var sub subscription
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 8<<10)).Decode(&sub); err != nil || sub.Endpoint == "" {
			http.Error(w, "invalid subscription", http.StatusBadRequest)
			return
		}
		s.remove(sub.Endpoint)
		w.WriteHeader(http.StatusNoContent)
	})
	// /registered lets a browser notice its subscription went stale, for
	// example after a fresh database replaced the VAPID keys and subscriptions.
	r.Post("/registered", func(w http.ResponseWriter, req *http.Request) {
		var sub subscription
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 8<<10)).Decode(&sub); err != nil || sub.Endpoint == "" {
			http.Error(w, "invalid subscription", http.StatusBadRequest)
			return
		}
		var known bool
		if err := s.db.QueryRowContext(req.Context(), `SELECT EXISTS(SELECT 1 FROM push_subscriptions WHERE endpoint = ?)`, sub.Endpoint).Scan(&known); err != nil {
			http.Error(w, "could not check subscription", http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]bool{"known": known})
	})
	r.Post("/test", func(w http.ResponseWriter, req *http.Request) {
		n := s.Send(req.Context(), Message{Title: "Test notification", Body: "Phone alerts are working.", URL: "#settings", Tag: "test"})
		writeJSON(w, map[string]int{"sent": n})
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// withoutEndpoint drops the subscription endpoint from a transport error: the
// URL is a bearer capability for pushing to that device and must stay out of logs.
func withoutEndpoint(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}
