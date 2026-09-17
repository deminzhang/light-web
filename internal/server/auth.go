package server

import (
	"crypto/rand"
	"crypto/subtle"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

// cookieName 是隐私站点的会话 cookie;路径限定在 /privacy 下,主站拿不到。
const cookieName = "privacy"

// sessions 是内存态会话表:服务重启后需要重新输密码。
type sessions struct {
	mu sync.Mutex
	m  map[string]time.Time
}

func newSessions() *sessions { return &sessions{m: map[string]time.Time{}} }

// create 生成会话令牌并记录过期时间。
func (s *sessions) create(ttl time.Duration) string {
	tok := rand.Text()
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, exp := range s.m { // 顺手清掉过期会话
		if now.After(exp) {
			delete(s.m, k)
		}
	}
	s.m[tok] = now.Add(ttl)
	return tok
}

func (s *sessions) valid(tok string) bool {
	if tok == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.m[tok]
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		delete(s.m, tok)
		return false
	}
	return true
}

func (s *sessions) drop(tok string) {
	if tok == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, tok)
}

func cookieToken(r *http.Request) string {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

// safeNext 只允许跳回隐私站内部,避免被当成开放重定向利用。
func safeNext(p string) string {
	if !strings.HasPrefix(p, "/privacy") || strings.Contains(p, "//") {
		return "/privacy/"
	}
	return p
}

func (s *site) loginForm(w http.ResponseWriter, r *http.Request) {
	data := s.page("login", "")
	data.Title = "密码 - " + s.siteName()
	data.LoginNext = safeNext(r.URL.Query().Get("next"))
	s.render(w, "login.html", data)
}

func (s *site) loginSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "400 表单解析失败", http.StatusBadRequest)
		return
	}
	next := safeNext(r.FormValue("next"))
	want := s.srv.cfg.PrivacyPass
	if subtle.ConstantTimeCompare([]byte(r.FormValue("pass")), []byte(want)) != 1 {
		log.Printf("隐私站密码错误,来自 %s", r.RemoteAddr)
		time.Sleep(500 * time.Millisecond) // 拖慢暴力尝试
		data := s.page("login", "")
		data.Title = "密码 - " + s.siteName()
		data.LoginNext = next
		data.Err = "密码错误"
		w.WriteHeader(http.StatusUnauthorized)
		s.render(w, "login.html", data)
		return
	}
	tok := s.srv.sessions.create(s.srv.cfg.Session)
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    tok,
		Path:     "/privacy",
		MaxAge:   int(s.srv.cfg.Session.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (s *site) logout(w http.ResponseWriter, r *http.Request) {
	s.srv.sessions.drop(cookieToken(r))
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    "",
		Path:     "/privacy",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/privacy/login", http.StatusSeeOther)
}
