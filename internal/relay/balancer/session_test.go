package balancer

import (
	"testing"
	"time"

	"github.com/bestruirui/octopus/internal/model"
)

func TestDeleteStickyRemovesSession(t *testing.T) {
	Reset()
	SetSticky(1, "gpt-4o", 10, 20)
	if entry := GetSticky(1, "gpt-4o", 60*time.Second); entry == nil || entry.ChannelKeyID != 20 {
		t.Fatalf("expected sticky session to exist before delete, got %#v", entry)
	}

	DeleteSticky(1, "gpt-4o")
	if entry := GetSticky(1, "gpt-4o", 60*time.Second); entry != nil {
		t.Fatalf("expected sticky session to be deleted, got %#v", entry)
	}
}


func TestDemoteChannelReordersCandidatesAndClearsSticky(t *testing.T) {
	Reset()
	group := model.Group{
		ID:              33,
		Name:            "deepseek-v4.1-flash",
		Mode:            model.GroupModeFailover,
		SessionKeepTime: 300,
		Items: []model.GroupItem{
			{ChannelID: 161, ModelName: "deepseek-v4.1-flash", Priority: 1},
			{ChannelID: 166, ModelName: "DeepSeek-Flash", Priority: 2},
			{ChannelID: 167, ModelName: "DeepSeek-Flash", Priority: 3},
		},
	}

	SetSticky(1, "deepseek-v4.1-flash", 161, 10)
	DemoteChannel(1, "deepseek-v4.1-flash", 161, DefaultContentFilterDemoteTTL)

	if entry := GetSticky(1, "deepseek-v4.1-flash", time.Minute); entry != nil {
		t.Fatalf("expected sticky pointing to demoted channel to be cleared, got %#v", entry)
	}

	// Same apiKeyID gets channel 161 demoted to the tail (166 -> 167 -> 161).
	it := NewIteratorWithPreference(group, 1, "deepseek-v4.1-flash", &SessionEntry{ChannelID: 161, ChannelKeyID: 10})
	var order []int
	for it.Next() {
		order = append(order, it.Item().ChannelID)
	}
	if len(order) != 3 || order[0] != 166 || order[1] != 167 || order[2] != 161 {
		t.Fatalf("unexpected demoted order for key 1: %v", order)
	}

	// Different apiKeyID is unaffected (161 stays priority 1).
	itOther := NewIterator(group, 2, "deepseek-v4.1-flash")
	if !itOther.Next() || itOther.Item().ChannelID != 161 {
		t.Fatalf("demotion leaked across apiKeyID: first=%d", itOther.Item().ChannelID)
	}

	// When all channels are demoted, keep original order so the pool is never empty.
	DemoteChannel(1, "deepseek-v4.1-flash", 166, DefaultContentFilterDemoteTTL)
	DemoteChannel(1, "deepseek-v4.1-flash", 167, DefaultContentFilterDemoteTTL)
	itAll := NewIterator(group, 1, "deepseek-v4.1-flash")
	var allOrder []int
	for itAll.Next() {
		allOrder = append(allOrder, itAll.Item().ChannelID)
	}
	if len(allOrder) != 3 || allOrder[0] != 161 || allOrder[1] != 166 || allOrder[2] != 167 {
		t.Fatalf("unexpected order when all channels demoted: %v", allOrder)
	}

	// Clearing demotion restores priority order.
	ClearChannelDemotion(1, "deepseek-v4.1-flash", 161)
	itRestored := NewIterator(group, 1, "deepseek-v4.1-flash")
	if !itRestored.Next() || itRestored.Item().ChannelID != 161 {
		t.Fatalf("expected channel 161 restored to first, got %d", itRestored.Item().ChannelID)
	}
}
