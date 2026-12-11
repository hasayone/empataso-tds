package admin

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hasayone/empataso-tds/internal/config"
	"github.com/hasayone/empataso-tds/internal/security"
)

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.loginClosed(r) {
		writeErr(w, http.StatusServiceUnavailable, "login unavailable")
		return
	}
	ip := s.clientIP(r)

	// The limiter goes first, and its failure answers 500 before any password
	// is looked at. That ordering is the whole point.
	//
	// A wrong password answers 401. A right password with the session store
	// down answers 500, because issueSession cannot write the session. Two
	// different answers to "was that the password" is an oracle: with the
	// limiter previously swallowing the storage error into a fail-open true, an
	// unlimited stream of guesses could be run against a dead Redis and be told
	// which one was correct. Nobody could log in during that window — but the
	// password was learned, and Redis comes back.
	//
	// Refusing before the comparison removes the answer instead of hiding it.
	// It does not remove the window entirely: Redis can still die between this
	// check and issueSession, with an argon2 verification in between. That
	// residue is the width of one hash, and every probe of it costs the
	// attacker a hash and a slot in the limiter. Closing it completely would
	// take making both branches do the same work — writing and discarding a
	// session on every failure — which puts a scanner's traffic into the same
	// Redis the engine keeps its counters in. Not worth it. Do not read this as
	// "the oracle is gone": it is narrowed to the gap between here and
	// issueSession, and moving the limiter would widen it back.
	if s.cfg.Limiter != nil {
		allowed, err := s.cfg.Limiter.Allow(r.Context(), ip)
		if err != nil {
			s.logWarn("login limiter unavailable, refusing before the password check", "ip", ip, "err", err)
			writeErr(w, http.StatusServiceUnavailable, errSessionStoreText)
			return
		}
		if !allowed {
			writeRetryLater(w, msgTooManyAttempts, LoginLimitWindow)
			return
		}
	}

	var body struct{ Login, Password string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}

	if !s.hashes.enter() {
		if n := s.hashes.report(); n > 0 {
			s.logWarn("login verifications refused: hashing slots exhausted", "since_last", n)
		}
		writeRetryLater(w, msgTooManyAttempts, time.Second)
		return
	}
	hash, uid, userOK := s.credentialFor(body.Login)
	// Both halves are evaluated. With "!userOK || !VerifyPassword(...)" Go
	// short-circuits: a wrong user name returns in microseconds while the right
	// one costs argon2's hundred milliseconds, and the administrator's login
	// name reads off the clock. Constant-time EqualTokens right next to it buys
	// nothing while the operator above it leaks the answer. credentialFor always
	// supplies a hash to verify (DummyHash when the user is unknown) so argon2
	// still runs and timing stays comparable.
	passOK := security.VerifyPassword(body.Password, hash)
	s.hashes.leave()

	if !userOK || !passOK {
		// The submitted login is not logged. People type their password into
		// the user name box, and this line goes to a collector that outlives
		// the password. The fingerprint is keyed with a value generated at
		// startup, so a scanner still reads as one repeated login and a spray
		// as many different ones, while a dictionary run against the log
		// finds nothing.
		s.logWarn("admin login failed", "ip", ip, "login_fp", s.loginFP(body.Login))
		writeErr(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	csrf, err := s.issueSession(w, r, uid)
	if err != nil {
		s.logWarn("admin login: session was not issued", "ip", ip, "err", err)
		if errors.Is(err, errSessionStore) {
			writeErr(w, http.StatusServiceUnavailable, errSessionStoreText)
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"csrf": csrf})
}

// loginFP is a short keyed fingerprint of a submitted login name, for telling a
// scanner (one value, many attempts) from a spray (many values) without putting
// the value itself into a log.
//
// Keyed, not plain: eight bytes of bare SHA-256 are sixty-four bits, which is
// plenty to confirm a guess, so a plain digest of a mistyped password is a
// crackable artefact sitting in the log. The key is generated per process, so
// the fingerprints are comparable within one run — the window anyone actually
// looks at — and useless for linking activity across restarts or for testing a
// dictionary against.
func (s *Server) loginFP(login string) string {
	m := hmac.New(sha256.New, s.loginFPKey)
	m.Write([]byte(login))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:8])
}

// errSessionStore marks an issueSession failure caused by the session store,
// as opposed to a missing user or a failed random source.
var errSessionStore = errors.New("admin: session store unavailable")

// errSessionStoreText is the error text of the login answer when the session
// store refused the write; the SPA maps it to a message in the user's language.
const errSessionStoreText = "session store unavailable"

// issueSession creates a fresh session bound to the current password, sets the
// cookie and returns the new CSRF token. uid empty selects the environment
// administrator; otherwise the session is tied to that users.json record.
// It returns an error that matches errSessionStore when the store did not take
// the session, and no cookie is set in that case.
func (s *Server) issueSession(w http.ResponseWriter, r *http.Request, uid string) (string, error) {
	token, err1 := security.RandomToken()
	csrf, err2 := security.RandomToken()
	if err1 != nil {
		return "", err1
	}
	if err2 != nil {
		return "", err2
	}
	sess := security.Session{
		CSRF:    csrf,
		Created: time.Now(),
	}
	if uid == "" {
		sess.User = s.cfg.AdminUser
		sess.PwFP = s.current().fp
	} else {
		u, ok := s.userByID(uid)
		if !ok || !u.Active(time.Now()) || u.Hash == "" {
			return "", fmt.Errorf("admin: user %q is not active", uid)
		}
		sess.User = u.Login
		sess.UID = u.ID
		sess.PwFP = u.Fingerprint()
	}
	if err := s.cfg.Sessions.Create(r.Context(), token, sess, s.cfg.SessionTTL); err != nil {
		return "", fmt.Errorf("%w: %w", errSessionStore, err)
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: token, Path: "/",
		HttpOnly: true, Secure: s.cookieSecure(r), SameSite: http.SameSiteStrictMode,
		Expires: time.Now().Add(s.cfg.SessionTTL),
	})
	return csrf, nil
}

// expireCookie tells the browser to drop the session cookie name.
func (s *Server) expireCookie(w http.ResponseWriter, r *http.Request, name string) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: s.cookieSecure(r), SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		_ = s.cfg.Sessions.Delete(r.Context(), c.Value)
	}
	s.expireCookie(w, r, cookieName)
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

// meRole names the role of the current user in GET /api/me.
type meRole struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// meResponse is the JSON body of GET /api/me for the SPA.
// Access is the access in force: the role access for a user with a role.
// Hidden is the enforced hidden set, sorted and never null: journal field names
// plus the money group ids "profit" and "cost" when covered.
type meResponse struct {
	User       string            `json:"user"`
	UID        string            `json:"uid,omitempty"`
	Type       security.UserType `json:"type"`
	CSRF       string            `json:"csrf"`
	Engine     string            `json:"engine"`
	Prefs      security.Prefs    `json:"prefs"`
	Pages      []string          `json:"pages"`
	Access     *security.Access  `json:"access,omitempty"`
	Role       *meRole           `json:"role,omitempty"`
	Hidden     []string          `json:"hidden"`
	Boards     []config.Board    `json:"boards,omitempty"`
	Current    string            `json:"current,omitempty"`
	DefaultID  string            `json:"default_id,omitempty"`
	Switchable bool              `json:"switchable"`
	Email      string            `json:"email,omitempty"`
	// UniqMaxSeconds is the ceiling of the uniqueness window in Redis; a campaign
	// window above it counts for this long.
	UniqMaxSeconds int `json:"uniq_max_seconds"`
	IconKind       string  `json:"icon_kind,omitempty"`
	IconText       string  `json:"icon_text,omitempty"`
	HasIconGif     bool    `json:"has_icon_gif,omitempty"`
	IconFrameX     float64 `json:"icon_frame_x,omitempty"`
	IconFrameY     float64 `json:"icon_frame_y,omitempty"`
	IconFrameScale float64 `json:"icon_frame_scale,omitempty"`
	// ManagePartnerAccounts and ManageNetworkTemplates are the optional
	// privileges of this session. The environment owner has both. Everyone
	// else has a privilege only when the access in force stores it and is
	// not read-only. The panel shows the write buttons from these fields.
	ManagePartnerAccounts  bool `json:"manage_partner_accounts"`
	ManageNetworkTemplates bool `json:"manage_network_templates"`
	// EditStreams is true when this session may change streams of campaigns
	// it can see, and turn those streams on or off. An administrator always
	// has it. A read-only access does not. It does not grant campaign settings.
	EditStreams bool `json:"edit_streams"`
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	out := meResponse{
		User:   sess.User,
		CSRF:   sess.CSRF,
		Engine: s.linkBase(),
		Type:   security.UserAdmin,
		Hidden: []string{},
	}
	out.UniqMaxSeconds = int(s.cfg.UniqMax / time.Second)
	out.ManagePartnerAccounts, out.ManageNetworkTemplates = s.sessionPrivileges(sess)
	out.EditStreams = s.sessionEditStreams(sess)
	if sess.UID != "" {
		u, ok := s.userByID(sess.UID)
		if ok {
			out.UID = u.ID
			out.Type = u.Type
			out.Prefs = u.Prefs
			acc := s.accessOf(u)
			out.Pages = userPages(u, acc)
			if u.Type != security.UserAdmin {
				out.Access = &acc
				out.Role = s.roleOf(u)
				out.Hidden = hiddenList(s.viewerFrom(r.Context()))
			}
		}
	} else {
		out.Pages = rootPages()
		if email, ok := s.adminEmail.Load().(string); ok {
			out.Email = email
		}
		if lang := s.adminLang(); lang != "" {
			out.Prefs.Lang = lang
		}
		if tz := s.adminTZ(); tz != "" {
			out.Prefs.TZ = tz
		}
	}
	if boards, meta, err := s.visibleBoardItems(r.Context(), sess); err == nil {
		out.Boards = boards
		out.DefaultID = meta.defaultID
		out.Switchable = meta.switchable
	}
	if bs, ok := r.Context().Value(boardKey).(boardSession); ok {
		out.Current = bs.current
		if out.DefaultID == "" {
			out.DefaultID = bs.defaultID
		}
		if len(out.Boards) == 0 {
			out.Switchable = bs.switchable
		}
	} else if out.DefaultID != "" {
		out.Current = out.DefaultID
	}
	if icon, err := s.profileIconFor(sess); err == nil && icon.Kind != "" {
		out.IconKind = icon.Kind
		out.IconText = icon.Text
		out.HasIconGif = icon.HasGif
		out.IconFrameX = icon.FrameX
		out.IconFrameY = icon.FrameY
		out.IconFrameScale = icon.FrameScale
	}
	writeJSON(w, http.StatusOK, out)
}

// roleOf returns the role of u for the SPA, nil when u has none or the role is gone.
func (s *Server) roleOf(u security.User) *meRole {
	if u.RoleID == "" || s.roles == nil {
		return nil
	}
	role, ok := s.roles.Get(u.RoleID)
	if !ok {
		return nil
	}
	return &meRole{ID: role.ID, Name: role.Name}
}

// linkBase is the engine address shown in campaign links and postbacks.
// PublicURL is used when set, so a Docker-internal EngineURL is not opened in the browser.
// An empty PublicURL falls back to EngineURL. The result has no trailing slash.
func (s *Server) linkBase() string {
	if u := strings.TrimRight(strings.TrimSpace(s.cfg.PublicURL), "/"); u != "" {
		return u
	}
	return strings.TrimRight(strings.TrimSpace(s.cfg.EngineURL), "/")
}

// handlePassword changes the password for the current session (argon2id).
// Root sessions update the administrator hash and optional password file;
// users.json sessions update only that user's record.
func (s *Server) handlePassword(w http.ResponseWriter, r *http.Request) {
	var body struct{ Old, New string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	sess := sessionFrom(r.Context())
	if sess.UID != "" {
		s.handleUserPasswordChange(w, r, sess, body.Old, body.New)
		return
	}
	s.handleRootPasswordChange(w, r, body.Old, body.New)
}

// handleUserPasswordChange verifies the old password against users.json, stores
// newPw, revokes the current cookie, and issues a fresh session. Errors are
// written to w as HTTP 4xx/5xx; success returns 200 with status and csrf.
func (s *Server) handleUserPasswordChange(w http.ResponseWriter, r *http.Request, sess security.Session, oldPw, newPw string) {
	u, ok := s.userByID(sess.UID)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !security.VerifyPassword(oldPw, u.Hash) {
		writeErr(w, http.StatusUnauthorized, "incorrect current password")
		return
	}
	if len(newPw) < 6 {
		writeErr(w, http.StatusBadRequest, "password too short (min. 6)")
		return
	}
	if err := s.setUserPassword(u.ID, newPw); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	if c, err := sessionCookie(r); err == nil {
		_ = s.cfg.Sessions.Delete(r.Context(), c.Value)
	}
	csrf, err := s.issueSession(w, r, u.ID)
	if err != nil {
		s.logWarn("session reissue after user password change failed", "err", err)
		writeJSON(w, http.StatusOK, map[string]string{"status": "changed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "changed", "csrf": csrf})
}

// handleRootPasswordChange verifies the old administrator password, writes the
// new hash to the password file when configured, publishes it in memory, and
// reissues the session cookie. Errors are written to w; success returns 200.
func (s *Server) handleRootPasswordChange(w http.ResponseWriter, r *http.Request, oldPw, newPw string) {
	if !security.VerifyPassword(oldPw, s.currentHash()) {
		writeErr(w, http.StatusUnauthorized, "incorrect current password")
		return
	}
	if len(newPw) < 6 {
		writeErr(w, http.StatusBadRequest, "password too short (min. 6)")
		return
	}
	hash, err := security.HashPassword(newPw)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	// One lock around the whole change. The write and the switch have to land
	// in the same order for everyone: with two changes in flight, the disk
	// keeps whichever renamed last while memory keeps whichever locked last,
	// and the process then runs on a password the file does not hold. Nothing
	// reveals that until the next restart.
	s.pwWrite.Lock()
	defer s.pwWrite.Unlock()

	// Validate before the file, not after. A hash that cannot be decoded must
	// never reach disk: the file outlives this process, and the next start
	// would refuse to boot with no way left to log in and fix it.
	if err := security.ValidateHash(hash); err != nil {
		s.logWarn("refusing to store an unusable password hash", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	// Persist first, switch in memory second: a failed write must not leave the
	// process running on a password that survives no restart.
	if s.cfg.PasswordFile != "" {
		if err := writeFileAtomic(s.cfg.PasswordFile, []byte(hash), 0o600); err != nil {
			s.logWarn("password file write failed", "err", err)
			writeErr(w, http.StatusInternalServerError, "failed to save (check EMTDS_ADMIN_PASSWORD_FILE)")
			return
		}
	}
	if err := s.publish(hash); err != nil {
		s.logWarn("password hash published after the write failed validation", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}

	// Every session issued under the old password is now invalid, including
	// this one — hand the caller a fresh cookie and CSRF token so the panel
	// keeps working, and drop the old token from the store.
	if c, err := sessionCookie(r); err == nil {
		_ = s.cfg.Sessions.Delete(r.Context(), c.Value)
	}
	csrf, err := s.issueSession(w, r, "")
	if err != nil {
		s.logWarn("session reissue after password change failed", "err", err)
		writeJSON(w, http.StatusOK, map[string]string{"status": "changed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "changed", "csrf": csrf})
}
