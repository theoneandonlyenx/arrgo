package authapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/theoneandonlyenx/arrgo/internal/auth"

	"github.com/go-chi/chi/v5"
)

type Handler struct {
	userService    *auth.UserService
	sessionService *auth.SessionService
	// SetupPending reports whether the setup screen is unfinished; nil means it is done.
	SetupPending func() bool
}

const minPasswordLength = 8

func New(userSvc *auth.UserService, sessionSvc *auth.SessionService) *Handler {
	return &Handler{
		userService:    userSvc,
		sessionService: sessionSvc,
	}
}

func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Post("/login", h.handleLogin)
	r.Post("/logout", h.handleLogout)
	r.Get("/check", h.handleAuthCheck)
	r.Post("/setup", h.handleSetup)
	r.With(h.sessionService.RequireAuth).Post("/password", h.handleChangePassword)
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type loginResponse struct {
	Success  bool   `json:"success"`
	Message  string `json:"message,omitempty"`
	Username string `json:"username,omitempty"`
}

func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(loginResponse{
			Success: false,
			Message: "Invalid request body",
		})
		return
	}

	user, err := h.userService.Authenticate(req.Username, req.Password)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		json.NewEncoder(w).Encode(loginResponse{
			Success: false,
			Message: "Invalid credentials",
		})
		return
	}

	h.signIn(w, r, user)
}

func (h *Handler) signIn(w http.ResponseWriter, r *http.Request, user *auth.User) {
	sessionID, err := h.sessionService.CreateSession(user)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, loginResponse{Message: "Failed to create session"})
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookieName,
		Value:    sessionID,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(auth.SessionDuration.Seconds()),
	})
	writeJSON(w, http.StatusOK, loginResponse{Success: true, Username: user.Username})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// handleSetup is the only unauthenticated write: it creates the first admin
// and works only while no user exists.
func (h *Handler) handleSetup(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, loginResponse{Message: "Invalid request body"})
		return
	}
	username := strings.TrimSpace(req.Username)
	if username == "" {
		writeJSON(w, http.StatusBadRequest, loginResponse{Message: "Choose a username"})
		return
	}
	if utf8.RuneCountInString(req.Password) < minPasswordLength {
		writeJSON(w, http.StatusBadRequest, loginResponse{Message: "Use a password of at least 8 characters"})
		return
	}
	user, err := h.userService.CreateFirstUser(username, req.Password)
	if errors.Is(err, auth.ErrUserExists) {
		writeJSON(w, http.StatusForbidden, loginResponse{Message: "An admin account already exists. Sign in instead."})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, loginResponse{Message: "Failed to create the admin account"})
		return
	}
	h.signIn(w, r, user)
}

type changePasswordRequest struct {
	CurrentPassword string `json:"currentPassword"`
	NewPassword     string `json:"newPassword"`
}

// handleChangePassword signs out every other session and gives this browser a
// fresh one, so the person changing the password stays signed in.
func (h *Handler) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req changePasswordRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, loginResponse{Message: "Invalid request body"})
		return
	}
	userID, _ := auth.GetUserIDFromContext(r.Context())
	current, err := h.userService.GetUser(userID)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, loginResponse{Message: "Sign in again"})
		return
	}
	if _, err := h.userService.Authenticate(current.Username, req.CurrentPassword); err != nil {
		writeJSON(w, http.StatusForbidden, loginResponse{Message: "Your current password is not right"})
		return
	}
	if utf8.RuneCountInString(req.NewPassword) < minPasswordLength {
		writeJSON(w, http.StatusBadRequest, loginResponse{Message: "Use a password of at least 8 characters"})
		return
	}
	if err := h.userService.SetPassword(current.Username, req.NewPassword); err != nil {
		writeJSON(w, http.StatusInternalServerError, loginResponse{Message: "Failed to change the password"})
		return
	}
	h.signIn(w, r, current)
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(auth.SessionCookieName)
	if err == nil && cookie.Value != "" {
		_ = h.sessionService.DeleteSession(cookie.Value)
	}

	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

// AuthCheckResponse.Setup is "admin" while no account exists (shown to anyone)
// and "settings" while the setup screen is unfinished (shown only when signed in).
type AuthCheckResponse struct {
	Authenticated bool   `json:"authenticated"`
	Username      string `json:"username,omitempty"`
	Setup         string `json:"setup,omitempty"`
}

func (h *Handler) handleAuthCheck(w http.ResponseWriter, r *http.Request) {
	var sessionData *auth.SessionData
	cookie, err := r.Cookie(auth.SessionCookieName)
	if err == nil {
		sessionData, err = h.sessionService.GetSession(cookie.Value)
	}
	if err != nil {
		out := AuthCheckResponse{}
		if has, err := h.userService.HasUsers(); err == nil && !has {
			out.Setup = "admin"
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	out := AuthCheckResponse{Authenticated: true, Username: sessionData.Username}
	if h.SetupPending != nil && h.SetupPending() {
		out.Setup = "settings"
	}
	writeJSON(w, http.StatusOK, out)
}

// isHTTPS trusts X-Forwarded-Proto because ArrGo is commonly run behind a TLS-terminating reverse proxy.
func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}
