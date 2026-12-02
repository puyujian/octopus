package sitesync

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
)

func TestSyncAccountReadsPaginatedTokenGroupsFromDetails(t *testing.T) {
	ctx := setupProjectTestDB(t)
	listCalls, detailCalls, keyCalls := 0, 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/token/":
			listCalls++
			if r.URL.Query().Get("page_size") != "100" {
				t.Error("expected page_size pagination alias")
			}
			if r.URL.Query().Get("page") == "1" {
				fmt.Fprint(w, `{"success":true,"data":{"page":1,"page_size":2,"total":3,"items":[{"id":1,"name":"claude","key":"claude***key","status":1},{"id":2,"name":"openai","key":"openai-full-key","group":"OpenAI","status":1}]}}`)
			} else if r.URL.Query().Get("page") == "2" {
				fmt.Fprint(w, `{"success":true,"data":{"page":2,"page_size":2,"total":3,"items":[{"id":3,"name":"deepseek","key":"deepseek-full-key","status":1}]}}`)
			} else {
				t.Errorf("unexpected page: %s", r.URL.RawQuery)
			}
		case "/api/token/1", "/api/token/3":
			detailCalls++
			if r.URL.Path == "/api/token/1" {
				fmt.Fprint(w, `{"success":true,"data":{"id":1,"group":"Claude"}}`)
			} else {
				fmt.Fprint(w, `{"success":true,"data":{"id":3,"group":"DeepSeek"}}`)
			}
		case "/api/token/1/key":
			keyCalls++
			fmt.Fprint(w, `{"success":true,"data":{"key":"claude-full-key"}}`)
		case "/api/user/self/groups":
			fmt.Fprint(w, `{"success":true,"data":{"Claude":{},"OpenAI":{},"DeepSeek":{}}}`)
		case "/api/user_group_map":
			fmt.Fprint(w, `{"success":true,"data":[]}`)
		case "/models":
			key := r.Header.Get("Authorization")
			if strings.Contains(key, "*") || !strings.HasPrefix(key, "Bearer sk-") {
				t.Errorf("model discovery used an unresolved key")
			}
			fmt.Fprint(w, `{"data":[{"id":"gpt-4o-mini"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	site := &model.Site{Name: "hyx-compatible", Platform: model.SitePlatformNewAPI, BaseURL: server.URL, Enabled: true}
	if err := op.SiteCreate(site, ctx); err != nil {
		t.Fatal(err)
	}
	account := &model.SiteAccount{SiteID: site.ID, Name: "managed", CredentialType: model.SiteCredentialTypeAccessToken, AccessToken: "access", Enabled: true}
	if err := op.SiteAccountCreate(account, ctx); err != nil {
		t.Fatal(err)
	}
	result, err := SyncAccount(ctx, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.TokenCount != 3 || result.GroupCount != 3 || result.ModelCount != 1 || result.ChannelCount != 1 {
		t.Fatalf("expected three source groups in a single projection: %+v", result)
	}
	stored, err := op.SiteAccountGet(account.ID, ctx)
	if err != nil {
		t.Fatal(err)
	}
	groups := make(map[string]int)
	for _, token := range stored.Tokens {
		groups[token.GroupKey]++
		if !model.IsReadySiteToken(token) {
			t.Errorf("expected ready key in group %s", token.GroupKey)
		}
	}
	if len(groups) != 3 || groups["Claude"] != 1 || groups["OpenAI"] != 1 || groups["DeepSeek"] != 1 {
		t.Fatalf("incorrect token groups: %v", groups)
	}
	if listCalls != 2 || detailCalls != 2 || keyCalls != 1 {
		t.Fatalf("unexpected requests: lists=%d details=%d keys=%d", listCalls, detailCalls, keyCalls)
	}
}

func TestFetchManagedTokenItemsRejectsIncompleteMetadata(t *testing.T) {
	for _, scenario := range []string{"repeated page", "failed later page", "failed detail", "mismatched detail"} {
		t.Run(scenario, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/api/token/" {
					if strings.Contains(scenario, "page") {
						if scenario == "failed later page" && r.URL.Query().Get("page") == "2" {
							w.WriteHeader(http.StatusServiceUnavailable)
							return
						}
						fmt.Fprint(w, `{"data":{"total":2,"items":[{"id":1,"key":"key","group":"Claude"}]}}`)
					} else {
						fmt.Fprint(w, `{"data":{"items":[{"id":1,"key":"key"}]}}`)
					}
				} else if scenario == "mismatched detail" {
					fmt.Fprint(w, `{"data":{"id":2,"group":"OpenAI"}}`)
				} else {
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			items, err := fetchManagedTokenItems(context.Background(), &model.Site{Platform: model.SitePlatformNewAPI, BaseURL: server.URL}, &model.SiteAccount{}, "access")
			if err == nil || items != nil {
				t.Fatalf("expected failure to prevent overwriting stored keys with partial or misgrouped data")
			}
		})
	}
}

func TestFetchManagedTokenItemsSupportsLegacyPagination(t *testing.T) {
	for _, oneBased := range []bool{false, true} {
		t.Run(fmt.Sprintf("oneBased=%t", oneBased), func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				if calls == 1 {
					if r.URL.Query().Get("p") != "0" {
						t.Error("expected original first-page parameter")
					}
					if oneBased {
						fmt.Fprint(w, `{"data":{"page":1,"total":2,"items":[{"id":1,"key":"first","group":""}]}}`)
					} else {
						fmt.Fprint(w, `{"total":2,"data":[{"id":1,"key":"first","group":""}]}`)
					}
				} else {
					expected := "1"
					if oneBased {
						expected = "2"
					}
					if r.URL.Query().Get("p") != expected {
						t.Errorf("expected p=%s, got %s", expected, r.URL.Query().Get("p"))
					}
					fmt.Fprint(w, `{"total":2,"data":[{"id":2,"key":"second","group":"default"}]}`)
				}
			}))
			defer server.Close()
			items, err := fetchManagedTokenItems(context.Background(), &model.Site{Platform: model.SitePlatformNewAPI, BaseURL: server.URL}, &model.SiteAccount{}, "access")
			if err != nil || len(items) != 2 || calls != 2 {
				t.Fatalf("expected complete legacy list without detail lookups: items=%d calls=%d err=%v", len(items), calls, err)
			}
		})
	}
}
