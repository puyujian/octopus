package handlers

import (
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/server/auth"
	"github.com/bestruirui/octopus/internal/server/middleware"
	"github.com/bestruirui/octopus/internal/server/resp"
	"github.com/bestruirui/octopus/internal/server/router"
	"github.com/gin-gonic/gin"
)

const (
	loginFailWindow         = time.Minute
	loginMaxFailuresPerIP   = 10
	loginLimiterMaxTracked  = 4096
)

type loginFailureLimiter struct {
	mu         sync.Mutex
	attempts   map[string][]time.Time
	now        func() time.Time
	maxTracked int
}

var adminLoginLimiter = newLoginFailureLimiter(time.Now)

func newLoginFailureLimiter(nowFn func() time.Time) *loginFailureLimiter {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &loginFailureLimiter{
		attempts:   make(map[string][]time.Time),
		now:        nowFn,
		maxTracked: loginLimiterMaxTracked,
	}
}

func (l *loginFailureLimiter) reset() {
	l.mu.Lock()
	l.attempts = make(map[string][]time.Time)
	l.mu.Unlock()
}

func (l *loginFailureLimiter) pruneSlice(times []time.Time, cutoff time.Time) []time.Time {
	keep := times[:0]
	for _, ts := range times {
		if ts.After(cutoff) {
			keep = append(keep, ts)
		}
	}
	return keep
}

// isBlocked returns true and Retry-After seconds if the IP has already reached
// loginMaxFailuresPerIP failed attempts within loginFailWindow.
func (l *loginFailureLimiter) isBlocked(ip string) (bool, int) {
	now := l.now()
	cutoff := now.Add(-loginFailWindow)

	l.mu.Lock()
	defer l.mu.Unlock()

	times, ok := l.attempts[ip]
	if !ok {
		return false, 0
	}
	times = l.pruneSlice(times, cutoff)
	if len(times) == 0 {
		delete(l.attempts, ip)
		return false, 0
	}
	l.attempts[ip] = times
	if len(times) < loginMaxFailuresPerIP {
		return false, 0
	}
	retryAfter := int(times[0].Add(loginFailWindow).Sub(now).Seconds()) + 1
	if retryAfter < 1 {
		retryAfter = 1
	}
	return true, retryAfter
}

func (l *loginFailureLimiter) recordFailure(ip string) {
	now := l.now()
	cutoff := now.Add(-loginFailWindow)

	l.mu.Lock()
	defer l.mu.Unlock()

	if existing, ok := l.attempts[ip]; ok {
		times := l.pruneSlice(existing, cutoff)
		l.attempts[ip] = append(times, now)
		return
	}

	limit := l.maxTracked
	if limit <= 0 {
		limit = loginLimiterMaxTracked
	}
	if len(l.attempts) >= limit {
		for k, ts := range l.attempts {
			kept := l.pruneSlice(ts, cutoff)
			if len(kept) == 0 {
				delete(l.attempts, k)
			} else {
				l.attempts[k] = kept
			}
		}
		for len(l.attempts) >= limit {
			var oldestKey string
			var oldestTime time.Time
			first := true
			for k, ts := range l.attempts {
				last := ts[len(ts)-1]
				if first || last.Before(oldestTime) {
					oldestKey = k
					oldestTime = last
					first = false
				}
			}
			if first {
				break
			}
			delete(l.attempts, oldestKey)
		}
	}
	l.attempts[ip] = []time.Time{now}
}

func (l *loginFailureLimiter) recordSuccess(ip string) {
	l.mu.Lock()
	delete(l.attempts, ip)
	l.mu.Unlock()
}

// loginRemoteIP extracts the peer IP directly from Request.RemoteAddr so forged
// X-Forwarded-For headers cannot bypass login brute-force protection.
func loginRemoteIP(req *http.Request) string {
	if req == nil {
		return "unknown"
	}
	raw := strings.TrimSpace(req.RemoteAddr)
	if raw == "" {
		return "unknown"
	}
	if host, _, err := net.SplitHostPort(raw); err == nil && host != "" {
		return host
	}
	return raw
}

func init() {
	router.NewGroupRouter("/api/v1/user").
		Use(middleware.RequireJSON()).
		AddRoute(
			router.NewRoute("/login", http.MethodPost).
				Handle(login),
		)
	router.NewGroupRouter("/api/v1/user").
		Use(middleware.Auth()).
		Use(middleware.RequireJSON()).
		AddRoute(
			router.NewRoute("/change-password", http.MethodPost).
				Handle(changePassword),
		).
		AddRoute(
			router.NewRoute("/change-username", http.MethodPost).
				Handle(changeUsername),
		).
		AddRoute(
			router.NewRoute("/status", http.MethodGet).
				Handle(status),
		)
}

func login(c *gin.Context) {
	clientIP := loginRemoteIP(c.Request)
	if blocked, retryAfter := adminLoginLimiter.isBlocked(clientIP); blocked {
		c.Header("Retry-After", strconv.Itoa(retryAfter))
		resp.Error(c, http.StatusTooManyRequests, "too many failed login attempts, please try again later")
		return
	}

	var user model.UserLogin
	if err := c.ShouldBindJSON(&user); err != nil {
		resp.InvalidJSON(c)
		return
	}
	if err := op.UserVerify(user.Username, user.Password); err != nil {
		adminLoginLimiter.recordFailure(clientIP)
		resp.InvalidCredentials(c)
		return
	}
	adminLoginLimiter.recordSuccess(clientIP)

	token, expire, err := auth.GenerateJWTToken(user.Expire)
	if err != nil {
		resp.InternalError(c)
		return
	}
	resp.Success(c, model.UserLoginResponse{Token: token, ExpireAt: expire})
}

func changePassword(c *gin.Context) {
	var user model.UserChangePassword
	if err := c.ShouldBindJSON(&user); err != nil {
		resp.InvalidJSON(c)
		return
	}
	newSecret, err := op.UserChangePassword(user.OldPassword, user.NewPassword)
	if err != nil {
		resp.ErrorWithAppError(c, http.StatusInternalServerError, err)
		return
	}
	auth.SetJWTSecret(newSecret)
	resp.Success(c, "password changed successfully")
}

func changeUsername(c *gin.Context) {
	var user model.UserChangeUsername
	if err := c.ShouldBindJSON(&user); err != nil {
		resp.InvalidJSON(c)
		return
	}
	if err := op.UserChangeUsername(user.NewUsername); err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp.Success(c, "username changed successfully")
}

func status(c *gin.Context) {
	resp.Success(c, "ok")
}
