package agents

import "testing"

func TestRestoreCodexRootAssignmentLineSkipsProfiles(t *testing.T) {
	raw := "model_provider = \"headroom\"\n\n[profiles.fast]\nmodel_provider = \"openai\"\n"
	got := restoreCodexRootAssignmentLine(raw, "model_provider", `model_provider = "anthropic"`)
	want := "model_provider = \"anthropic\"\n\n[profiles.fast]\nmodel_provider = \"openai\"\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}
