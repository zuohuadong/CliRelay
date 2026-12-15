package auth

import cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"

// weightedStickyCreditCapMultiplier bounds how much credit or debt an account
// can accumulate in smooth weighted round-robin while sticky sessions bypass
// fresh selection. Without a cap, a single long conversation would build an
// unbounded deficit that starves the account long after the session ends.
const weightedStickyCreditCapMultiplier = 32

type weightedCursorState struct {
	current   map[string]int
	tieCursor int
}

func ensureWeightedState(states map[string]*weightedCursorState, key string, limit int) map[string]*weightedCursorState {
	if states == nil {
		states = make(map[string]*weightedCursorState)
	}
	if _, ok := states[key]; !ok && len(states) >= limit {
		states = make(map[string]*weightedCursorState)
	}
	if _, ok := states[key]; !ok {
		states[key] = &weightedCursorState{current: make(map[string]int)}
	}
	return states
}

func weightedSelectionKey(provider, model string, opts cliproxyexecutor.Options) string {
	return tenantSelectionPrefix(opts.Metadata) + provider + ":" + canonicalModelKey(model) + ":" + weightedSelectionScope(opts.Metadata)
}

func clampWeightedScore(score, capAbs int) int {
	if capAbs <= 0 {
		return score
	}
	if score > capAbs {
		return capAbs
	}
	if score < -capAbs {
		return -capAbs
	}
	return score
}

// observeWeightedStickyPick credits non-bound accounts and debits the bound
// account when session stickiness honours an existing binding under weighted
// distribution, clamping scores within ±32*totalWeight so new conversations
// steer toward under-utilized accounts in proportion to configured weights.
func observeWeightedStickyPick(states map[string]*weightedCursorState, key string, available []*Auth, picked *Auth) {
	if len(available) == 0 || picked == nil || picked.ID == "" {
		return
	}
	state := states[key]
	if state == nil {
		state = &weightedCursorState{current: make(map[string]int)}
		states[key] = state
	}
	if state.current == nil {
		state.current = make(map[string]int)
	}

	activeIDs := make(map[string]struct{}, len(available))
	totalWeight := 0
	pickedPresent := false
	for _, auth := range available {
		if auth == nil {
			continue
		}
		activeIDs[auth.ID] = struct{}{}
		if auth.ID == picked.ID {
			pickedPresent = true
		}
		weight := authSelectionWeight(auth)
		if weight <= 0 {
			continue
		}
		totalWeight += weight
		state.current[auth.ID] += weight
	}
	for id := range state.current {
		if _, ok := activeIDs[id]; !ok {
			delete(state.current, id)
		}
	}
	if totalWeight <= 0 || !pickedPresent {
		return
	}
	state.current[picked.ID] -= totalWeight
	capAbs := totalWeight * weightedStickyCreditCapMultiplier
	for id, score := range state.current {
		state.current[id] = clampWeightedScore(score, capAbs)
	}
}

func pickWeightedAvailable(states map[string]*weightedCursorState, key string, available []*Auth) *Auth {
	if len(available) == 0 {
		return nil
	}
	state := states[key]
	if state == nil {
		state = &weightedCursorState{current: make(map[string]int)}
		states[key] = state
	}
	if state.current == nil {
		state.current = make(map[string]int)
	}

	activeIDs := make(map[string]struct{}, len(available))
	totalWeight := 0
	for _, auth := range available {
		if auth == nil {
			continue
		}
		activeIDs[auth.ID] = struct{}{}
		weight := authSelectionWeight(auth)
		if weight <= 0 {
			continue
		}
		totalWeight += weight
		state.current[auth.ID] += weight
	}
	for id := range state.current {
		if _, ok := activeIDs[id]; !ok {
			delete(state.current, id)
		}
	}
	if totalWeight <= 0 {
		return nil
	}

	start := 0
	if len(available) > 0 {
		start = state.tieCursor % len(available)
	}
	bestIndex := -1
	bestScore := 0
	for offset := 0; offset < len(available); offset++ {
		index := (start + offset) % len(available)
		score := state.current[available[index].ID]
		if bestIndex == -1 || score > bestScore {
			bestIndex = index
			bestScore = score
		}
	}
	if bestIndex < 0 {
		bestIndex = 0
	}
	selected := available[bestIndex]
	state.current[selected.ID] -= totalWeight
	capAbs := totalWeight * weightedStickyCreditCapMultiplier
	for id, score := range state.current {
		state.current[id] = clampWeightedScore(score, capAbs)
	}
	if state.tieCursor >= 2_147_483_640 {
		state.tieCursor = 0
	}
	state.tieCursor++
	return selected
}
