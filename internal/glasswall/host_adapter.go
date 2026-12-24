package glasswall

// BuildHostStatus returns per-agent status rows, learned entries, corruption flag, and load error
// for the local control panel host adapter without importing any UI package.
func BuildHostStatus(space string) (agents []map[string]any, learned any, corrupt bool, loadErr error) {
	cfg, err := Load(DefaultConfigPath())
	rows := make([]map[string]any, 0, len(KnownAgents()))
	for _, a := range KnownAgents() {
		rows = append(rows, map[string]any{
			"agent":         a,
			"zone":          ZoneLabel(a),
			"defaultMode":   DefaultModeForAgent(a),
			"effectiveMode": ResolveEffectiveMode(cfg, a, "", "", false),
			"spaceMode":     ResolveEffectiveMode(cfg, a, space, "", false),
			"learn":         cfg.IsLearnEnabled(a),
		})
	}
	entries := ListLearned(DefaultLearnedPath(), "", "")
	if entries == nil {
		entries = []LearnedEntry{}
	}
	return rows, entries, cfg.Corrupt(), err
}

// SaveHostMode persists an agent/space mode change and returns the normalized agent ID.
func SaveHostMode(agent, space, mode string) (string, error) {
	cfg, err := Load(DefaultConfigPath())
	if err != nil {
		return "", err
	}
	if err := cfg.SetMode(agent, space, mode); err != nil {
		return "", err
	}
	if err := Save(DefaultConfigPath(), cfg); err != nil {
		return "", err
	}
	return NormalizeAgentID(agent), nil
}

// SaveHostLearn persists an agent learn-mode toggle and returns the normalized agent ID.
func SaveHostLearn(agent string, enabled bool) (string, error) {
	cfg, err := Load(DefaultConfigPath())
	if err != nil {
		return "", err
	}
	if err := cfg.SetLearn(agent, enabled); err != nil {
		return "", err
	}
	if err := Save(DefaultConfigPath(), cfg); err != nil {
		return "", err
	}
	return NormalizeAgentID(agent), nil
}

// ApplyHostSuggested switches agent/space to Strict and clears applied learned prefixes.
func ApplyHostSuggested(agent, space string, appliedPrefixes []string) error {
	cfg, err := Load(DefaultConfigPath())
	if err != nil {
		return err
	}
	if err := cfg.SetMode(agent, space, ModeStrict); err != nil {
		return err
	}
	if err := Save(DefaultConfigPath(), cfg); err != nil {
		return err
	}
	_ = RemoveLearned(DefaultLearnedPath(), agent, appliedPrefixes)
	return nil
}
