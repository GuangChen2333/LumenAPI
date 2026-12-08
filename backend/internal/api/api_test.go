package api

import (
	"strings"
	"testing"
)

func TestIsWebURL(t *testing.T) {
	for in, want := range map[string]bool{
		"https://example.com":     true,
		"http://example.com/docs": true,
		"javascript:alert(1)":     false,
		"data:text/html,<script>": false,
		"ftp://example.com":       false,
		"https://":                false,
		"example.com":             false,
	} {
		if got := isWebURL(in); got != want {
			t.Errorf("%q: got %v want %v", in, got, want)
		}
	}
}

func TestChannelInputValidation(t *testing.T) {
	ok := channelInput{Name: "a", Kind: "sub2api", BaseURL: "https://a.com"}
	if msg := ok.valid(); msg != "" {
		t.Fatalf("valid input rejected: %s", msg)
	}
	bad := ok
	bad.Website = "javascript:alert(1)"
	if bad.valid() == "" {
		t.Error("javascript: website must be rejected")
	}
	bad = ok
	bad.Note = string(make([]rune, 501))
	if bad.valid() == "" {
		t.Error("over-long note must be rejected")
	}
	bad = ok
	bad.Website, bad.Note = "https://a.com", "备注"
	if msg := bad.valid(); msg != "" {
		t.Errorf("website+note rejected: %s", msg)
	}
	bad = ok
	bad.BaseURL = "a.com"
	if bad.valid() == "" {
		t.Error("address without scheme must be rejected")
	}
	if c := (&channelInput{Name: "a", Kind: "sub2api", BaseURL: "https://a.com/v1/"}).toChannel(); c.BaseURL != "https://a.com" || c.QuotaPerUnit != 500000 {
		t.Errorf("address must be normalized (no slash, no /v1) and quota defaulted: %+v", c)
	}
}

func TestGroupInput(t *testing.T) {
	ok := groupInput{Name: "default", APIKey: "k", FlatMultiplier: 0.8, DisabledModels: []string{"x"}}
	if msg := ok.valid("sub2api", true); msg != "" {
		t.Fatalf("rejected: %s", msg)
	}
	g := ok.toUpstream()
	if g.FlatMultiplier != 0.8 || !g.ActiveProbe || len(g.DisabledModels) != 1 {
		t.Errorf("%+v", g)
	}
	zero := groupInput{Name: "a", APIKey: "k"}
	if got := zero.toUpstream(); got.FlatMultiplier != 1 || !got.ActiveProbe || got.RateMode != "none" {
		t.Errorf("defaults: multiplier 1, active probe on: %+v", got)
	}
	off := false
	if (&groupInput{Name: "a", APIKey: "k", ActiveProbe: &off}).toUpstream().ActiveProbe {
		t.Error("explicit false must turn active probing off")
	}
	bad := ok
	bad.FlatMultiplier = -1
	if bad.valid("sub2api", true) == "" {
		t.Error("negative multiplier must be rejected")
	}
	if (&groupInput{Name: "a"}).valid("sub2api", true) == "" {
		t.Error("a new group needs a key")
	}
	if msg := (&groupInput{Name: "a"}).valid("sub2api", false); msg != "" {
		t.Errorf("editing may leave the key blank: %s", msg)
	}
	for _, kind := range []string{"sub2api", "newapi"} {
		if msg := (&groupInput{Name: "a", RateMode: "auto"}).valid(kind, false); msg != "" {
			t.Errorf("%s supports auto rates: %s", kind, msg)
		}
	}
	if (&groupInput{Name: "a", RateMode: "auto"}).valid("custom", false) == "" {
		t.Error("custom upstreams have no rate source")
	}
}

func TestScheduleInputValidation(t *testing.T) {
	ok := scheduleInput{Name: "夜间", Start: "23:00", End: "08:00"}
	if msg := ok.valid(); msg != "" {
		t.Fatalf("overnight window rejected: %s", msg)
	}
	for name, in := range map[string]scheduleInput{
		"empty name":     {Start: "23:00", End: "08:00"},
		"bad time":       {Name: "x", Start: "25:00", End: "08:00"},
		"same start/end": {Name: "x", Start: "08:00", End: "08:00"},
		"missing end":    {Name: "x", Start: "08:00"},
	} {
		if in.valid() == "" {
			t.Errorf("%s must be rejected", name)
		}
	}
}

func TestGroupModelMapInput(t *testing.T) {
	ok := groupInput{Name: "a", APIKey: "k", ModelMap: map[string]string{" opus ": " claude-opus-4.5 "}}
	if msg := ok.valid("sub2api", true); msg != "" {
		t.Fatal(msg)
	}
	if g := ok.toUpstream(); g.ModelMap["opus"] != "claude-opus-4.5" || len(g.ModelMap) != 1 {
		t.Fatalf("alias and target are trimmed: %v", g.ModelMap)
	}
	if g := (&groupInput{Name: "a"}).toUpstream(); g.ModelMap == nil {
		t.Fatal("model map is never nil")
	}
	for name, m := range map[string]map[string]string{
		"empty alias": {"": "x"}, "empty target": {"a": " "}, "self alias": {"a": "a"},
	} {
		if (&groupInput{Name: "a", APIKey: "k", ModelMap: m}).valid("sub2api", true) == "" {
			t.Errorf("%s must be rejected", name)
		}
	}
}

func TestChannelAccountCredentials(t *testing.T) {
	ok := channelInput{Name: "a", Kind: "newapi", BaseURL: "https://a.com", AccountToken: " tok ", AccountUserID: " 42 "}
	if msg := ok.valid(); msg != "" {
		t.Fatal(msg)
	}
	if c := ok.toChannel(); c.AccountToken != "tok" || c.AccountUserID != "42" || c.ClearAccountToken {
		t.Fatalf("trimmed and kept for new-api: %+v", c)
	}
	// 只对 new-api 有意义,换成别的类型时清掉
	other := channelInput{Name: "a", Kind: "sub2api", BaseURL: "https://a.com", AccountToken: "tok", AccountUserID: "42"}
	if c := other.toChannel(); c.AccountToken != "" || c.AccountUserID != "" || !c.ClearAccountToken {
		t.Fatalf("not kept for other kinds: %+v", c)
	}
	// 留空表示不修改,显式要求才清除
	blank := channelInput{Name: "a", Kind: "newapi", BaseURL: "https://a.com"}
	if c := blank.toChannel(); c.AccountToken != "" || c.ClearAccountToken {
		t.Fatalf("blank keeps the stored token: %+v", c)
	}
	clear := channelInput{Name: "a", Kind: "newapi", BaseURL: "https://a.com", ClearAccountToken: true}
	if c := clear.toChannel(); !c.ClearAccountToken {
		t.Fatal("explicit clear")
	}
	for name, in := range map[string]channelInput{
		"user id not numeric": {Name: "a", Kind: "newapi", BaseURL: "https://a.com", AccountUserID: "4x2"},
		"user id too long":    {Name: "a", Kind: "newapi", BaseURL: "https://a.com", AccountUserID: "1234567890123"},
		"token with newline":  {Name: "a", Kind: "newapi", BaseURL: "https://a.com", AccountToken: "a\nb"},
		"token too long":      {Name: "a", Kind: "newapi", BaseURL: "https://a.com", AccountToken: strings.Repeat("x", 501)},
	} {
		if in.valid() == "" {
			t.Errorf("%s must be rejected", name)
		}
	}
}
