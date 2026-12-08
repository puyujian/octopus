package balancer

import (
	"fmt"
	"sync"
	"time"
)

// SessionEntry 会话保持条目
type SessionEntry struct {
	ChannelID    int
	ChannelKeyID int
	Timestamp    time.Time
}

// DefaultContentFilterDemoteTTL is the short-term demotion window applied to a
// channel for a given (apiKeyID, requestModel) after upstream content_filter.
const DefaultContentFilterDemoteTTL = 15 * time.Minute

type demotionEntry struct {
	ChannelID int
	ExpiresAt time.Time
}

// 全局会话存储
var globalSession sync.Map   // key: string -> value: *SessionEntry
var globalDemotions sync.Map // key: "apiKeyID:requestModel:channelID" -> value: *demotionEntry

func demotionKey(apiKeyID int, requestModel string, channelID int) string {
	return fmt.Sprintf("%d:%s:%d", apiKeyID, requestModel, channelID)
}

// DemoteChannel temporarily moves channelID to the tail of candidate selection
// for (apiKeyID, requestModel) and clears sticky affinity if it pointed there.
func DemoteChannel(apiKeyID int, requestModel string, channelID int, ttl time.Duration) {
	if channelID <= 0 || ttl <= 0 {
		return
	}
	globalDemotions.Store(demotionKey(apiKeyID, requestModel, channelID), &demotionEntry{
		ChannelID: channelID,
		ExpiresAt: time.Now().Add(ttl),
	})
	if v, ok := globalSession.Load(sessionKey(apiKeyID, requestModel)); ok {
		if entry, ok := v.(*SessionEntry); ok && entry.ChannelID == channelID {
			globalSession.Delete(sessionKey(apiKeyID, requestModel))
		}
	}
}

// IsChannelDemoted reports whether channelID is currently demoted for (apiKeyID, requestModel).
func IsChannelDemoted(apiKeyID int, requestModel string, channelID int) bool {
	if channelID <= 0 {
		return false
	}
	key := demotionKey(apiKeyID, requestModel, channelID)
	v, ok := globalDemotions.Load(key)
	if !ok {
		return false
	}
	entry := v.(*demotionEntry)
	if time.Now().After(entry.ExpiresAt) {
		globalDemotions.Delete(key)
		return false
	}
	return true
}

// ClearChannelDemotion removes any active demotion for (apiKeyID, requestModel, channelID).
func ClearChannelDemotion(apiKeyID int, requestModel string, channelID int) {
	if channelID <= 0 {
		return
	}
	globalDemotions.Delete(demotionKey(apiKeyID, requestModel, channelID))
}

// sessionKey 生成会话键：apiKeyID:requestModel
func sessionKey(apiKeyID int, requestModel string) string {
	return fmt.Sprintf("%d:%s", apiKeyID, requestModel)
}

// GetSticky 获取粘性通道（ttl 内有效）
// ttl 由 Group.SessionKeepTime 决定，返回 nil 表示无有效会话
func GetSticky(apiKeyID int, requestModel string, ttl time.Duration) *SessionEntry {
	key := sessionKey(apiKeyID, requestModel)
	v, ok := globalSession.Load(key)
	if !ok {
		return nil
	}
	entry := v.(*SessionEntry)

	if time.Since(entry.Timestamp) > ttl {
		// 过期，惰性清除
		globalSession.Delete(key)
		return nil
	}

	return entry
}

// SetSticky 写入/更新粘性记录
func SetSticky(apiKeyID int, requestModel string, channelID, keyID int) {
	key := sessionKey(apiKeyID, requestModel)
	globalSession.Store(key, &SessionEntry{
		ChannelID:    channelID,
		ChannelKeyID: keyID,
		Timestamp:    time.Now(),
	})
}

func DeleteSticky(apiKeyID int, requestModel string) {
	globalSession.Delete(sessionKey(apiKeyID, requestModel))
}

func resetStickyByChannel(channelID int) {
	globalSession.Range(func(key, value any) bool {
		entry, ok := value.(*SessionEntry)
		if ok && entry.ChannelID == channelID {
			globalSession.Delete(key)
		}
		return true
	})
	globalDemotions.Range(func(key, value any) bool {
		entry, ok := value.(*demotionEntry)
		if ok && entry.ChannelID == channelID {
			globalDemotions.Delete(key)
		}
		return true
	})
}
