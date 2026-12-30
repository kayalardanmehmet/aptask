package protocol

import "testing"

func TestWorkspaceSettingsDefaultsAndResolve(t *testing.T) {
	def := DefaultWorkspaceSettings()
	if def.DefaultModelTier != ModelTierBalanced {
		t.Fatalf("expected balanced default tier, got %q", def.DefaultModelTier)
	}

	// Verify built-in agy defaults (helium / neon / carbon @ high).
	for _, tc := range []struct {
		tier       ModelTier
		wantModel  string
		wantEffort string
	}{
		{ModelTierFast, "gemini-helium", "high"},
		{ModelTierBalanced, "gemini-4-neon", "high"},
		{ModelTierDeep, "gemini-4-carbon", "high"},
		{ModelTierDefault, "gemini-4-neon", "high"},
	} {
		effTier, spec := def.Resolve(RunnerAntigravity, tc.tier)
		wantTier := tc.tier
		if wantTier == ModelTierDefault {
			wantTier = ModelTierBalanced
		}
		if effTier != wantTier || spec.Model != tc.wantModel || spec.Effort != tc.wantEffort {
			t.Fatalf("agy resolve(%q) = (%q, %+v), want (%q, %q/%q)", tc.tier, effTier, spec, wantTier, tc.wantModel, tc.wantEffort)
		}
	}

	// Verify built-in claude defaults (haiku / sonnet / opus @ high).
	for _, tc := range []struct {
		tier       ModelTier
		wantModel  string
		wantEffort string
	}{
		{ModelTierFast, "haiku", "high"},
		{ModelTierBalanced, "sonnet", "high"},
		{ModelTierDeep, "opus", "high"},
	} {
		effTier, spec := def.Resolve(RunnerClaude, tc.tier)
		if effTier != tc.tier || spec.Model != tc.wantModel || spec.Effort != tc.wantEffort {
			t.Fatalf("claude resolve(%q) = (%q, %+v), want (%q, %q/%q)", tc.tier, effTier, spec, tc.tier, tc.wantModel, tc.wantEffort)
		}
	}

	// Partial custom override preserves unspecified defaults cleanly.
	custom := NormalizeWorkspaceSettings(WorkspaceSettings{
		DefaultModelTier: ModelTierDeep,
		RunnerTiers: map[RunnerType]RunnerTierMap{
			RunnerClaude: {
				Deep: TierModelSpec{Model: "claude-opus-4-6", Effort: "xhigh"},
			},
		},
	})
	effTier, spec := custom.Resolve(RunnerClaude, ModelTierDefault)
	if effTier != ModelTierDeep || spec.Model != "claude-opus-4-6" || spec.Effort != "xhigh" {
		t.Fatalf("custom claude default resolve = (%q, %+v)", effTier, spec)
	}
	_, agyFast := custom.Resolve(RunnerAntigravity, ModelTierFast)
	if agyFast.Model != "gemini-helium" || agyFast.Effort != "high" {
		t.Fatalf("expected agy fast default preserved, got %+v", agyFast)
	}
}
