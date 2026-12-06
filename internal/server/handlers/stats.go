package handlers

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/server/middleware"
	"github.com/bestruirui/octopus/internal/server/resp"
	"github.com/bestruirui/octopus/internal/server/router"
	"github.com/gin-gonic/gin"
)

const statsCacheSummaryTTL = 30 * time.Second

type statsCacheEntry struct {
	summary   op.CacheUsageSummary
	expiresAt time.Time
}

var (
	statsCacheSummaryMu   sync.RWMutex
	statsCacheSummaryData = make(map[string]statsCacheEntry)
	statsCacheNowFunc     = time.Now
)

func resetStatsCacheSummaryForTest() {
	statsCacheSummaryMu.Lock()
	statsCacheSummaryData = make(map[string]statsCacheEntry)
	statsCacheSummaryMu.Unlock()
}

func init() {
	router.NewGroupRouter("/api/v1/stats").
		Use(middleware.Auth()).
		AddRoute(
			router.NewRoute("/today", http.MethodGet).
				Handle(getStatsToday),
		).
		AddRoute(
			router.NewRoute("/daily", http.MethodGet).
				Handle(getStatsDaily),
		).
		AddRoute(
			router.NewRoute("/hourly", http.MethodGet).
				Handle(getStatsHourly),
		).
		AddRoute(
			router.NewRoute("/total", http.MethodGet).
				Handle(getStatsTotal),
		).
		AddRoute(
			router.NewRoute("/cache", http.MethodGet).
				Handle(getStatsCache),
		).
		AddRoute(
			router.NewRoute("/apikey", http.MethodGet).
				Handle(getStatsAPIKey),
		)
}

func getStatsToday(c *gin.Context) {
	resp.Success(c, op.StatsTodayGet())
}

func getStatsDaily(c *gin.Context) {
	statsDaily, err := op.StatsGetDaily(c.Request.Context())
	if err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp.Success(c, statsDaily)
}

func getStatsHourly(c *gin.Context) {
	resp.Success(c, op.StatsHourlyGet())
}

func getStatsTotal(c *gin.Context) {
	resp.Success(c, op.StatsTotalGet())
}

func getStatsCache(c *gin.Context) {
	period := c.DefaultQuery("period", "1")
	var since time.Time
	now := statsCacheNowFunc()
	if period != "all" {
		days, err := strconv.Atoi(period)
		if err != nil || (days != 1 && days != 7 && days != 30) {
			resp.Error(c, http.StatusBadRequest, "invalid statistics period")
			return
		}
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		since = today.AddDate(0, 0, 1-days)
	}

	// Include local date in cache key for relative windows so day rollover invalidates automatically.
	cacheKey := period
	if period != "all" {
		cacheKey = period + ":" + now.Format("20060102")
	}

	statsCacheSummaryMu.RLock()
	if entry, ok := statsCacheSummaryData[cacheKey]; ok && now.Before(entry.expiresAt) {
		summary := entry.summary
		statsCacheSummaryMu.RUnlock()
		resp.Success(c, summary)
		return
	}
	statsCacheSummaryMu.RUnlock()

	summary, err := op.StatsCacheSummary(c.Request.Context(), since)
	if err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	statsCacheSummaryMu.Lock()
	// Prune stale date-keyed entries while storing the fresh value.
	for k, v := range statsCacheSummaryData {
		if !now.Before(v.expiresAt) {
			delete(statsCacheSummaryData, k)
		}
	}
	statsCacheSummaryData[cacheKey] = statsCacheEntry{
		summary:   summary,
		expiresAt: now.Add(statsCacheSummaryTTL),
	}
	statsCacheSummaryMu.Unlock()

	resp.Success(c, summary)
}

func getStatsAPIKey(c *gin.Context) {
	resp.Success(c, op.StatsAPIKeyList())
}
