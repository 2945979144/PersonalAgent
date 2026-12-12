package tool

import (
	"context"
	"strings"
	"testing"

	"github.com/2945979144/PersonalAgent/internal/config"
)

func TestBuiltins_LoadSkillAndAskUser(t *testing.T) {
	reg := NewRegistry()
	RegisterBuiltins(reg, config.DefaultSkills)

	defs := reg.Definitions()
	if len(defs) != 2 {
		t.Fatalf("expected 2 core builtin tools, got %d", len(defs))
	}

	// Valid load_skill
	ls, ok := reg.Get("load_skill")
	if !ok {
		t.Fatal("load_skill not registered")
	}
	res, err := ls.Execute(context.Background(), ExecContext{SessionID: "s1", RunID: "r1"}, `{"skill_id":"ops_recruit_writer"}`)
	if err != nil {
		t.Fatalf("load_skill failed: %v", err)
	}
	if !strings.Contains(res.Output, "三版招募文") {
		t.Fatalf("unexpected load_skill output: %s", res.Output)
	}

	// Unknown skill returns ValidationError for self-correction
	if _, err := ls.Execute(context.Background(), ExecContext{}, `{"skill_id":"nonexistent"}`); !IsValidationError(err) {
		t.Fatalf("expected ValidationError for unknown skill, got %v", err)
	}

	// Valid ask_user
	au, ok := reg.Get("ask_user")
	if !ok {
		t.Fatal("ask_user not registered")
	}
	auRes, err := au.Execute(context.Background(), ExecContext{}, `{"question":"请问具体活动时间是几点？","options":["19:30","14:30"]}`)
	if err != nil {
		t.Fatalf("ask_user failed: %v", err)
	}
	if !auRes.PauseForUserInput {
		t.Fatal("expected PauseForUserInput=true")
	}
}
