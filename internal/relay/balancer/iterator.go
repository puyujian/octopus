package balancer

import (
	"fmt"
	"slices"
	"time"

	"github.com/bestruirui/octopus/internal/model"
)

// Iterator 统一的负载均衡迭代器
// 内部编排：策略排序 + 粘性优先 + 决策追踪
type Iterator struct {
	candidates  []iteratorCandidate
	index       int
	stickyIdx   int // 粘性通道在 candidates 中的位置，-1 表示无
	stickyKeyID int
	modelName   string // 请求模型名（用于熔断检查）

	// 内嵌追踪
	attempts []model.ChannelAttempt
	count    int
	OnChange func([]model.ChannelAttempt)
}

type iteratorCandidate struct {
	model.GroupItem
	siteRoute     *model.SiteModelCandidate
	lowestPrice   bool
	hasSiteBackup bool
}

// NewIterator 创建负载均衡迭代器
// 自动处理：策略排序 + 粘性通道提前
func NewIterator(group model.Group, apiKeyID int, requestModel string) *Iterator {
	return NewIteratorWithPreference(group, apiKeyID, requestModel, nil)
}

// NewIteratorWithPreference 创建带优先通道偏好的负载均衡迭代器。
// preferred 非空时，会优先把指定通道提前到候选列表最前面。
func NewIteratorWithPreference(group model.Group, apiKeyID int, requestModel string, preferred *SessionEntry) *Iterator {
	b := GetBalancer(group.Mode)
	ranked := b.Candidates(group.Items)
	candidates := make([]iteratorCandidate, 0, len(ranked))
	for _, item := range ranked {
		if len(item.SiteCandidates) == 0 {
			candidates = append(candidates, iteratorCandidate{GroupItem: item})
			continue
		}
		for i := range item.SiteCandidates {
			route := &item.SiteCandidates[i]
			source := item
			source.ChannelID = route.ChannelID
			source.SiteCandidates = nil
			first := item.SiteCandidates[0].Ratio
			samePrice := first != nil && route.Ratio != nil && *first == *route.Ratio
			candidates = append(candidates, iteratorCandidate{
				GroupItem: source, siteRoute: route, lowestPrice: i == 0 || samePrice,
				hasSiteBackup: i+1 < len(item.SiteCandidates),
			})
		}
	}

	stickyIdx := -1
	stickyKeyID := 0
	if preferred != nil && preferred.ChannelID > 0 && !IsChannelDemoted(apiKeyID, requestModel, preferred.ChannelID) {
		for i, item := range candidates {
			if item.ChannelID == preferred.ChannelID {
				moveCandidateFirst(candidates, i)
				stickyIdx = 0
				stickyKeyID = preferred.ChannelKeyID
				break
			}
		}
	}
	if stickyIdx < 0 && group.SessionKeepTime > 0 {
		stickyTTL := time.Duration(group.SessionKeepTime) * time.Second
		if sticky := GetSticky(apiKeyID, requestModel, stickyTTL); sticky != nil && !IsChannelDemoted(apiKeyID, requestModel, sticky.ChannelID) {
			for i, item := range candidates {
				if item.ChannelID == sticky.ChannelID && (item.siteRoute == nil || item.lowestPrice) {
					moveCandidateFirst(candidates, i)
					stickyIdx = 0
					stickyKeyID = sticky.ChannelKeyID
					break
				}
			}
		}
	}
	if len(candidates) > 1 {
		normal := make([]iteratorCandidate, 0, len(candidates))
		demoted := make([]iteratorCandidate, 0)
		for _, item := range candidates {
			if IsChannelDemoted(apiKeyID, requestModel, item.ChannelID) {
				demoted = append(demoted, item)
			} else {
				normal = append(normal, item)
			}
		}
		if len(demoted) > 0 && len(normal) > 0 {
			candidates = append(normal, demoted...)
		}
	}

	return &Iterator{
		candidates:  candidates,
		index:       -1,
		stickyIdx:   stickyIdx,
		stickyKeyID: stickyKeyID,
		modelName:   requestModel,
	}
}

func moveCandidateFirst(candidates []iteratorCandidate, index int) {
	preferred := candidates[index]
	copy(candidates[1:index+1], candidates[:index])
	candidates[0] = preferred
}

// Next 移动到下一个候选，返回 false 表示遍历完成
func (it *Iterator) Next() bool {
	it.index++
	return it.index < len(it.candidates)
}

// Item 返回当前候选的 GroupItem
func (it *Iterator) Item() model.GroupItem {
	return it.candidates[it.index].GroupItem
}

func (it *Iterator) HasSiteBackup() bool {
	return it.candidates[it.index].hasSiteBackup
}

func (it *Iterator) SelectChannelKey(channel *model.Channel, opts ...model.ChannelKeySelectOptions) model.ChannelKey {
	route := it.candidates[it.index].siteRoute
	if route == nil || len(route.KeyIDs) == 0 {
		return channel.GetChannelKey(opts...)
	}
	eligible := *channel
	eligible.Keys = make([]model.ChannelKey, 0, len(route.KeyIDs))
	for _, key := range channel.Keys {
		if slices.Contains(route.KeyIDs, key.ID) {
			eligible.Keys = append(eligible.Keys, key)
		}
	}
	return eligible.GetChannelKey(opts...)
}

// IsSticky 当前候选是否为粘性通道
func (it *Iterator) IsSticky() bool {
	return it.stickyIdx >= 0 && it.index == it.stickyIdx
}

func (it *Iterator) StickyKeyID() int {
	if !it.IsSticky() {
		return 0
	}
	return it.stickyKeyID
}

// Len 返回候选列表长度
func (it *Iterator) Len() int {
	return len(it.candidates)
}

// Index 返回当前迭代位置（0-based）
func (it *Iterator) Index() int {
	return it.index
}

// Skip 记录当前通道被跳过（通道禁用、无Key、类型不兼容等）
func (it *Iterator) Skip(channelID, channelKeyID int, channelName, msg string) {
	it.count++
	it.attempts = append(it.attempts, model.ChannelAttempt{
		ChannelID:    channelID,
		ChannelKeyID: channelKeyID,
		ChannelName:  channelName,
		ModelName:    it.candidates[it.index].ModelName,
		AttemptNum:   it.count,
		Status:       model.AttemptSkipped,
		Sticky:       it.IsSticky(),
		Msg:          msg,
	})
}

// SkipCircuitBreak 检查熔断状态，若已熔断自动记录（含剩余冷却时间）并返回 true
func (it *Iterator) SkipCircuitBreak(channelID, channelKeyID int, channelName string) bool {
	modelName := it.candidates[it.index].ModelName
	tripped, remaining := IsTripped(channelID, channelKeyID, modelName)
	if !tripped {
		return false
	}
	msg := "circuit breaker tripped"
	if remaining > 0 {
		msg = fmt.Sprintf("circuit breaker tripped, remaining cooldown: %ds", int(remaining.Seconds()))
	}
	it.count++
	it.attempts = append(it.attempts, model.ChannelAttempt{
		ChannelID:    channelID,
		ChannelKeyID: channelKeyID,
		ChannelName:  channelName,
		ModelName:    modelName,
		AttemptNum:   it.count,
		Status:       model.AttemptCircuitBreak,
		Sticky:       it.IsSticky(),
		Msg:          msg,
	})
	return true
}

// StartAttempt 开始一次真实转发尝试，返回 Span 用于记录结果
func (it *Iterator) StartAttempt(channelID int, key model.ChannelKey, channelName string) *AttemptSpan {
	it.count++
	span := &AttemptSpan{
		attempt: model.ChannelAttempt{
			ChannelID:    channelID,
			ChannelKeyID: key.ID,
			KeyRemark:    key.Remark,
			ChannelName:  channelName,
			ModelName:    it.candidates[it.index].ModelName,
			AttemptNum:   it.count,
			Sticky:       it.IsSticky(),
		},
		startTime: time.Now(),
		iter:      it,
	}
	if it.OnChange != nil {
		snapshot := slices.Clone(it.attempts)
		running := span.attempt
		running.Status = model.AttemptRunning
		it.OnChange(append(snapshot, running))
	}
	return span
}

// Attempts 返回所有决策记录（交给日志模块持久化）
func (it *Iterator) Attempts() []model.ChannelAttempt {
	return it.attempts
}

func (it *Iterator) ContinueAttempts(previous *Iterator) {
	it.attempts = slices.Clone(previous.attempts)
	it.count = previous.count
}

// RecordFollowup includes real upstream continuation calls in request history.
func (it *Iterator) RecordFollowup(attempt model.ChannelAttempt) {
	it.count++
	attempt.AttemptNum = it.count
	attempt.Sticky = it.IsSticky()
	it.attempts = append(it.attempts, attempt)
	if it.OnChange != nil {
		it.OnChange(slices.Clone(it.attempts))
	}
}

// AttemptSpan 管理单次通道尝试的生命周期（计时、状态、结果）
type AttemptSpan struct {
	attempt   model.ChannelAttempt
	startTime time.Time
	iter      *Iterator
	ended     bool
}

// End 结束尝试：设置状态，自动计算耗时，追加到 Iterator
func (s *AttemptSpan) End(status model.AttemptStatus, statusCode int, msg string) {
	if s.ended {
		return
	}
	s.ended = true
	s.attempt.Status = status
	s.attempt.Duration = int(time.Since(s.startTime).Milliseconds())
	s.attempt.Msg = msg
	s.iter.attempts = append(s.iter.attempts, s.attempt)
	if s.attempt.Status != model.AttemptSuccess && s.iter.OnChange != nil {
		s.iter.OnChange(slices.Clone(s.iter.attempts))
	}
}

// Duration 返回从开始到现在的耗时
func (s *AttemptSpan) Duration() time.Duration {
	return time.Since(s.startTime)
}
