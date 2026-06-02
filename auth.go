package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
)

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func randomToken() string {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		log.Fatal(err)
	}
	return hex.EncodeToString(buf)
}

func (s *server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.isAuthed(r) {
			next(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		http.Redirect(w, r, "/login", http.StatusFound)
	}
}

func (s *server) isAuthed(r *http.Request) bool {
	cookie, err := r.Cookie("meeting_summary_session")
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(s.sessionToken)) == 1
}

func (s *server) handleLoginPage(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, loginPageHTML)
}

func (s *server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求 JSON 无效")
		return
	}
	if subtle.ConstantTimeCompare([]byte(req.Username), []byte(s.cfg.LoginUser)) != 1 ||
		subtle.ConstantTimeCompare([]byte(req.Password), []byte(s.cfg.LoginPass)) != 1 {
		writeError(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "meeting_summary_session",
		Value:    s.sessionToken,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   86400,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *server) handleLogout(w http.ResponseWriter, _ *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     "meeting_summary_session",
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

const loginPageHTML = `<!doctype html>
<html lang="zh-CN">
  <head>
    <meta charset="utf-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1" />
    <title>会议纪要登录</title>
    <style>
      :root { color-scheme: light; --bg:#eef3f8; --panel:#fff; --text:#111827; --muted:#64748b; --line:#d8e1ec; --accent:#1666d8; --danger:#bd3228; }
      * { box-sizing: border-box; }
      body { margin:0; min-height:100vh; display:grid; place-items:center; background:var(--bg); color:var(--text); font-family: Inter, ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", "Microsoft YaHei", sans-serif; }
      .login { width:min(420px, calc(100vw - 32px)); padding:28px; border:1px solid var(--line); border-radius:8px; background:var(--panel); box-shadow:0 18px 44px rgba(15,23,42,.1); }
      h1 { margin:0 0 6px; font-size:24px; letter-spacing:0; }
      p { margin:0 0 22px; color:var(--muted); font-size:14px; }
      label { display:grid; gap:7px; margin-bottom:14px; color:var(--muted); font-size:13px; font-weight:650; }
      input { height:42px; padding:0 12px; border:1px solid var(--line); border-radius:8px; font:inherit; color:var(--text); outline:none; }
      input:focus { border-color:rgba(22,102,216,.72); box-shadow:0 0 0 3px rgba(22,102,216,.14); }
      button { width:100%; height:42px; border:0; border-radius:8px; background:var(--accent); color:#fff; font:inherit; font-weight:720; cursor:pointer; }
      button:disabled { opacity:.7; cursor:wait; }
      .error { min-height:22px; margin-top:12px; color:var(--danger); font-size:14px; }
    </style>
  </head>
  <body>
    <form class="login" id="loginForm">
      <h1>会议记录总结系统</h1>
      <p>请输入账号密码继续使用本地会议纪要服务。</p>
      <label>用户名<input id="username" autocomplete="username" autofocus /></label>
      <label>密码<input id="password" type="password" autocomplete="current-password" /></label>
      <button id="loginBtn" type="submit">登录</button>
      <div class="error" id="message"></div>
    </form>
    <script>
      const form = document.getElementById("loginForm");
      const btn = document.getElementById("loginBtn");
      const message = document.getElementById("message");
      form.addEventListener("submit", async (event) => {
        event.preventDefault();
        btn.disabled = true;
        message.textContent = "";
        try {
          const res = await fetch("/api/login", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({
              username: document.getElementById("username").value,
              password: document.getElementById("password").value,
            }),
          });
          const data = await res.json();
          if (!res.ok) throw new Error(data.error || "登录失败");
          location.href = "/";
        } catch (err) {
          message.textContent = err.message || "登录失败";
        } finally {
          btn.disabled = false;
        }
      });
    </script>
  </body>
</html>`
