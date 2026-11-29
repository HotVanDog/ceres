package web

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

const sessionCookieName = "ceres_web_session"

type sessionStore struct {
	mu     sync.RWMutex
	tokens map[string]struct{}
}

func newSessionStore() *sessionStore {
	return &sessionStore{tokens: make(map[string]struct{})}
}

func (s *sessionStore) create() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	token := hex.EncodeToString(buf)
	s.mu.Lock()
	s.tokens[token] = struct{}{}
	s.mu.Unlock()
	return token, nil
}

func (s *sessionStore) valid(token string) bool {
	if token == "" {
		return false
	}
	s.mu.RLock()
	_, ok := s.tokens[token]
	s.mu.RUnlock()
	return ok
}

func (s *sessionStore) delete(token string) {
	if token == "" {
		return
	}
	s.mu.Lock()
	delete(s.tokens, token)
	s.mu.Unlock()
}

func (w *Web) authEnabled() bool {
	return w.password != ""
}

func (w *Web) authenticated(r *http.Request) bool {
	if !w.authEnabled() {
		return true
	}
	c, err := r.Cookie(sessionCookieName)
	if err != nil {
		return false
	}
	return w.sessions.valid(c.Value)
}

func isSecureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func setSessionCookie(rw http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(rw, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isSecureRequest(r),
	})
}

func clearSessionCookie(rw http.ResponseWriter, r *http.Request) {
	http.SetCookie(rw, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isSecureRequest(r),
		MaxAge:   -1,
	})
}

func safeNextPath(next string) string {
	if next == "" {
		return "/"
	}
	u, err := url.Parse(next)
	if err != nil || u.IsAbs() || u.Host != "" {
		return "/"
	}
	if !strings.HasPrefix(u.Path, "/") {
		return "/"
	}
	// Prevent protocol-relative or weird forms.
	if strings.HasPrefix(u.Path, "//") {
		return "/"
	}
	target := u.Path
	if u.RawQuery != "" {
		target += "?" + u.RawQuery
	}
	return target
}

func (w *Web) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if !w.authEnabled() {
			next.ServeHTTP(rw, r)
			return
		}

		path := r.URL.Path
		if path == "/login" || strings.HasPrefix(path, "/static/") {
			next.ServeHTTP(rw, r)
			return
		}

		if w.authenticated(r) {
			next.ServeHTTP(rw, r)
			return
		}

		if path == "/ws" || strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/download/") {
			http.Error(rw, "unauthorized", http.StatusUnauthorized)
			return
		}

		target := "/login?next=" + url.QueryEscape(r.URL.RequestURI())
		http.Redirect(rw, r, target, http.StatusSeeOther)
	})
}

func (w *Web) handleLoginPage(rw http.ResponseWriter, r *http.Request) {
	if !w.authEnabled() {
		http.Redirect(rw, r, "/", http.StatusSeeOther)
		return
	}
	if w.authenticated(r) {
		http.Redirect(rw, r, safeNextPath(r.URL.Query().Get("next")), http.StatusSeeOther)
		return
	}
	w.renderLoginPage(rw, r, http.StatusOK, "")
}

func (w *Web) handleLoginSubmit(rw http.ResponseWriter, r *http.Request) {
	if !w.authEnabled() {
		http.Redirect(rw, r, "/", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		w.renderLoginPage(rw, r, http.StatusBadRequest, "Invalid request.")
		return
	}

	password := r.FormValue("password")
	if subtle.ConstantTimeCompare([]byte(password), []byte(w.password)) != 1 {
		w.renderLoginPage(rw, r, http.StatusUnauthorized, "Incorrect password.")
		return
	}

	token, err := w.sessions.create()
	if err != nil {
		http.Error(rw, "failed to create session", http.StatusInternalServerError)
		return
	}
	setSessionCookie(rw, r, token)
	http.Redirect(rw, r, safeNextPath(r.FormValue("next")), http.StatusSeeOther)
}

func (w *Web) handleLogout(rw http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookieName); err == nil {
		w.sessions.delete(c.Value)
	}
	clearSessionCookie(rw, r)
	if strings.HasPrefix(r.Header.Get("Accept"), "application/json") || r.Header.Get("X-Requested-With") != "" {
		rw.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(rw, r, "/login", http.StatusSeeOther)
}

func (w *Web) renderLoginPage(rw http.ResponseWriter, r *http.Request, status int, errMsg string) {
	page, err := fs.ReadFile(staticFS, "static/login.html")
	if err != nil {
		http.Error(rw, "login page not found", http.StatusInternalServerError)
		return
	}

	next := safeNextPath(r.URL.Query().Get("next"))
	if r.Method == http.MethodPost {
		next = safeNextPath(r.FormValue("next"))
	}

	htmlStr := string(page)
	htmlStr = strings.ReplaceAll(htmlStr, "{{NEXT}}", htmlEscape(next))
	if errMsg == "" {
		htmlStr = strings.ReplaceAll(htmlStr, "{{ERROR_CLASS}}", "hidden")
		htmlStr = strings.ReplaceAll(htmlStr, "{{ERROR}}", "")
	} else {
		htmlStr = strings.ReplaceAll(htmlStr, "{{ERROR_CLASS}}", "")
		htmlStr = strings.ReplaceAll(htmlStr, "{{ERROR}}", htmlEscape(errMsg))
	}

	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	rw.Header().Set("Cache-Control", "no-store")
	rw.WriteHeader(status)
	_, _ = rw.Write([]byte(htmlStr))
}

func htmlEscape(s string) string {
	replacer := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&#39;",
	)
	return replacer.Replace(s)
}
