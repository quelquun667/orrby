package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
)

// Known logins (issue #86): the networks and devices a user proved their
// password from. An attempt from one seen in the last knownLoginMaxAge skips
// the per-username limit, so failures from other addresses cannot lock the
// user out of the places they use. A user coming from a new network without
// a device token is still subject to it.
//
// A login records its place, and so does an open session once a day (GET
// /auth/me, called each time the web app opens), so a user who stays logged
// in keeps their places.
const (
	knownLoginMaxAge = 60 * 24 * time.Hour
	// knownNetworksPerUser and knownDevicesPerUser bound the rows of one
	// user, each kind on its own: an attacker with an account and many
	// addresses only replaces their own oldest networks, never a device.
	knownNetworksPerUser = 20
	knownDevicesPerUser  = 10
	networkKeyPrefix     = "net:"
	deviceKeyPrefix      = "dev:"
	// A login rewrites a place only once it is loginTouchAfter old, so that
	// repeated logins do not write each time; an open session refreshes its
	// place once per sessionTouchAfter.
	loginTouchAfter   = time.Hour
	sessionTouchAfter = 24 * time.Hour
	// deviceCookiePrefix and the user's id name the cookie that holds a
	// random device token, set at each successful login and refreshed by an
	// open session; the server keeps only its hash. One cookie per user, so
	// two people sharing a browser keep their own. It is sent to the auth
	// routes only (login and me).
	deviceCookiePrefix = "orrby_device_"
	deviceCookiePath   = "/api/v1/auth/"
	maxDeviceTokenLen  = 128
	// maxDeviceCookies bounds the device cookies of one name read from a
	// request (a neighbouring domain can set more).
	maxDeviceCookies = 8
	// settingKnownLoginSalt holds the random key of the network keys, in hex.
	settingKnownLoginSalt = "known_login_salt"
	knownLoginSaltLen     = 32
)

// knownLoginSalt returns the key of the network keys (networkLoginKey), nil
// if there is none yet. With create, it makes one through q, which must be
// in a transaction that records a place: the salt only appears with the
// first known login. One that cannot be read counts as none and is replaced:
// the networks known so far stop matching, which only costs their users a
// login from a known place. A salt read from the database is kept in memory.
func (s *Server) knownLoginSalt(ctx context.Context, q *store.Queries, create bool) ([]byte, error) {
	if salt := s.loginSalt.Load(); salt != nil {
		return *salt, nil
	}
	v, err := q.GetSetting(ctx, settingKnownLoginSalt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if salt, err := hex.DecodeString(v); err == nil && len(salt) == knownLoginSaltLen {
		s.loginSalt.Store(&salt)
		return salt, nil
	}
	if !create {
		return nil, nil
	}
	salt := make([]byte, knownLoginSaltLen)
	_, _ = rand.Read(salt) // never fails (crypto/rand)
	// Not kept in memory: the transaction may still roll back.
	if err := q.SetSetting(ctx, store.SetSettingParams{Key: settingKnownLoginSalt, Value: hex.EncodeToString(salt)}); err != nil {
		return nil, err
	}
	return salt, nil
}

// deviceCookieName is the name of userID's device cookie.
func deviceCookieName(userID int64) string {
	return deviceCookiePrefix + strconv.FormatInt(userID, 10)
}

// networkLoginKey is the known-login key of a client network (limitIP): an
// HMAC-SHA256 under the instance's salt (knownLoginSalt), so the database
// holds no address. It is "" while there is no salt.
func (s *Server) networkLoginKey(ctx context.Context, q *store.Queries, network string, create bool) (string, error) {
	salt, err := s.knownLoginSalt(ctx, q, create)
	if salt == nil || err != nil {
		return "", err
	}
	m := hmac.New(sha256.New, salt)
	m.Write([]byte(network))
	return networkKeyPrefix + hex.EncodeToString(m.Sum(nil)), nil
}

// deviceToken is a device token the request carries, with its known-login
// key.
type deviceToken struct {
	token string
	key   string
	// legacy: read under the cookie's old name over https (#329), to be
	// set again under the __Host- one.
	legacy bool
}

// deviceTokens returns the device tokens the request carries for userID.
// It reads every cookie of that name, as a browser also sends those a
// neighbouring domain set: the caller keeps the one that is known. Over
// https (secure) the __Host- name comes first: once one is sent, the old
// name is not read (#329, cookieValue).
func deviceTokens(r *http.Request, userID int64, secure bool) []deviceToken {
	name := deviceCookieName(userID)
	cookies, legacy := r.CookiesNamed(cookieName(name, secure)), false
	if secure && len(cookies) == 0 {
		cookies, legacy = r.CookiesNamed(name), true
	}
	var tokens []deviceToken
	for _, c := range cookies {
		if len(tokens) == maxDeviceCookies {
			break
		}
		if c.Value == "" || len(c.Value) > maxDeviceTokenLen {
			continue
		}
		tokens = append(tokens, deviceToken{token: c.Value, key: deviceKeyOf(c.Value), legacy: legacy})
	}
	return tokens
}

func deviceKeyOf(token string) string {
	return deviceKeyPrefix + hex.EncodeToString(auth.HashSessionToken(token))
}

// knownDevice returns the first of the request's device tokens that is a
// known device of userID in known, or a zero deviceToken.
func (s *Server) knownDevice(known []auth.KnownLogin, r *http.Request, userID int64) deviceToken {
	for _, d := range deviceTokens(r, userID, s.secureCookies(r)) {
		if auth.NameLimitExemption(known, "", d.key, s.now(), knownLoginMaxAge) == auth.ExemptDevice {
			return d
		}
	}
	return deviceToken{}
}

func (s *Server) knownLogins(ctx context.Context, q *store.Queries, userID int64) ([]auth.KnownLogin, error) {
	rows, err := q.ListKnownLogins(ctx, store.ListKnownLoginsParams{UserID: userID, MaxRows: knownNetworksPerUser + knownDevicesPerUser})
	if err != nil {
		return nil, err
	}
	now := s.now()
	known := make([]auth.KnownLogin, len(rows))
	for i, r := range rows {
		// A date in the future (the clock went back) counts as now, and the
		// cleanup deletes it.
		last := time.Unix(r.LastLoginAt, 0)
		if last.After(now) {
			last = now
		}
		known[i] = auth.KnownLogin{Key: r.LoginKey, Last: last}
	}
	return known, nil
}

// recordPlace records that userID proved who they are from the client
// network ip (limitIP), with
// the device token device, or a new one if device is zero (so a token
// planted in a browser never becomes known). known are the user's known
// logins; a place in it touched less than touchAfter ago is left as it is.
// Only the user's knownNetworksPerUser most recent networks and
// knownDevicesPerUser most recent devices are kept. It returns
// the device token, and whether its row was written. The caller has checked
// the password or the session: nothing else may call it.
func (s *Server) recordPlace(ctx context.Context, q *store.Queries, userID int64, known []auth.KnownLogin,
	ip string, device deviceToken, touchAfter time.Duration,
) (deviceToken, bool, error) {
	now := s.now()
	network, err := s.networkLoginKey(ctx, q, ip, true)
	if err != nil {
		return deviceToken{}, false, err
	}
	if device.token == "" {
		t, _, err := auth.NewSessionToken()
		if err != nil {
			return deviceToken{}, false, err
		}
		device = deviceToken{token: t, key: deviceKeyOf(t)}
	}
	last := make(map[string]time.Time, len(known))
	for _, k := range known {
		last[k.Key] = k.Last
	}
	wroteDevice, wrote := false, false
	for _, key := range []string{network, device.key} {
		if t, ok := last[key]; ok && now.Sub(t) < touchAfter {
			continue
		}
		if err := q.TouchKnownLogin(ctx, store.TouchKnownLoginParams{
			UserID: userID, LoginKey: key, Now: now.Unix(),
		}); err != nil {
			return deviceToken{}, false, err
		}
		wrote = true
		wroteDevice = wroteDevice || key == device.key
	}
	if wrote {
		for prefix, keep := range map[string]int64{networkKeyPrefix: knownNetworksPerUser, deviceKeyPrefix: knownDevicesPerUser} {
			if _, err := q.TrimKnownLogins(ctx, store.TrimKnownLoginsParams{
				UserID: userID, Prefix: prefix, Keep: keep,
			}); err != nil {
				return deviceToken{}, false, err
			}
		}
	}
	return device, wroteDevice, nil
}

// errSessionGone stops refreshPlace when the session ended after the request
// loaded it.
var errSessionGone = errors.New("session ended")

// refreshPlace records the place of an open session, at most once per
// sessionTouchAfter: the client's network, and its device token, which gets
// a new value if it has none or an unknown one. It sets the device cookie
// again when it wrote the device row.
//
// The session is read again inside the transaction: a request loaded before
// a password change, a logout or the user's deletion must not record a place
// afterwards (a password change forgets every place; one recorded by the
// session it ended would let its holder skip the per-username limit).
func (s *Server) refreshPlace(w http.ResponseWriter, r *http.Request, sess *session) error {
	ctx := r.Context()
	userID := sess.user.ID
	known, err := s.knownLogins(ctx, s.q, userID)
	if err != nil {
		return err
	}
	device := s.knownDevice(known, r, userID)
	legacy := device.legacy
	var wrote bool
	err = s.withTx(ctx, func(q *store.Queries) error {
		_, err := q.GetSessionByTokenHash(ctx, store.GetSessionByTokenHashParams{
			TokenHash: sess.tokenHash, Now: s.now().Unix(),
		})
		if errors.Is(err, sql.ErrNoRows) {
			return errSessionGone
		}
		if err != nil {
			return err
		}
		device, wrote, err = s.recordPlace(ctx, q, userID, known, limitIP(s.clientIP(r)), device, sessionTouchAfter)
		if err != nil || device.key == sess.deviceKey {
			return err
		}
		return q.SetSessionDeviceKey(ctx, store.SetSessionDeviceKeyParams{DeviceKey: device.key, TokenHash: sess.tokenHash})
	})
	if errors.Is(err, errSessionGone) {
		return nil
	}
	if err != nil {
		return err
	}
	// A known device under the cookie's old name, over https, gets it
	// under the __Host- name (#329).
	if wrote || (legacy && device.token != "") {
		s.setDeviceCookie(w, r, userID, device.token)
	}
	return nil
}

// setDeviceCookie sets userID's device token cookie, valid knownLoginMaxAge,
// SameSite Strict and sent only to the auth routes over http; over https
// under the __Host- name, which requires Path=/ (#329), the old one
// cleared.
func (s *Server) setDeviceCookie(w http.ResponseWriter, r *http.Request, userID int64, token string) {
	c := s.newCookie(r, deviceCookieName(userID), deviceCookiePath, token) //nolint:gosec // Secure depends on the deployment, see secureCookies
	c.SameSite = http.SameSiteStrictMode
	c.Expires = s.now().Add(knownLoginMaxAge)
	c.MaxAge = int(knownLoginMaxAge.Seconds())
	http.SetCookie(w, c)
	s.clearLegacy(w, r, deviceCookieName(userID), deviceCookiePath)
}

func (s *Server) deleteOldKnownLogins(ctx context.Context) {
	now := s.now()
	n, err := s.q.DeleteOldKnownLogins(ctx, store.DeleteOldKnownLoginsParams{
		Before: now.Add(-knownLoginMaxAge).Unix(), Now: now.Unix(),
	})
	switch {
	case err != nil && ctx.Err() == nil:
		s.logger.Error("delete old known logins", "error", err.Error())
	case n > 0:
		s.logger.Info("deleted old known logins", "count", n)
	}
}

// writeNameRateLimited sends 429 rate_limited when the per-username limit
// refuses an attempt, saying what still works.
func writeNameRateLimited(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(auth.RetryAfterSeconds(wait)))
	writeError(w, http.StatusTooManyRequests, "rate_limited",
		"Too many failed attempts on this account from new places. Try again later, "+
			"or from a device or network you logged in from in the last 60 days.")
}
