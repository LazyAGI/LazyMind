package desktopupdate

import (
	"regexp"
	"sort"
	"strings"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/releaseversion"
)

var tagPrerelease = regexp.MustCompile(`^(alpha|beta|rc)\.(0|[1-9][0-9]*)$`)

func channelAllows(channel, version string) bool {
	core := strings.SplitN(version, "+", 2)[0]
	_, pre, hasPre := strings.Cut(core, "-")
	if !hasPre {
		return true
	}
	switch channel {
	case "tag":
		return tagPrerelease.MatchString(pre)
	case "canary", "personal-test":
		return true
	case "beta":
		return strings.HasPrefix(pre, "beta.") || pre == "beta" || strings.HasPrefix(pre, "rc.") || pre == "rc"
	default:
		return false
	}
}

func isPrerelease(version string) bool {
	core, _, _ := strings.Cut(version, "+")
	return strings.Contains(core, "-")
}

// Publication proofs and recovery of an already committed transaction check
// signed routes independently of the account now using the desktop.
func decide(p Policy, c Config, state LocalState) Decision {
	return decideRoute(p, c, state, false)
}

func decideRoute(p Policy, c Config, state LocalState, interactive bool) Decision {
	result := func(status, reason string) Decision { return Decision{Status: status, Reason: reason} }
	if p.MinUpdaterProtocol > c.UpdaterProtocol {
		return result("manual_required", "updater_protocol")
	}
	revoked := map[string]bool{}
	for _, id := range p.Revoked {
		revoked[id] = true
	}
	if revoked[c.ReleaseID] {
		return result("blocked", "source_revoked")
	}
	releases := map[string]*Release{}
	for index := range p.Releases {
		releases[p.Releases[index].ID] = &p.Releases[index]
	}
	source := releases[c.ReleaseID]
	if _, err := releaseversion.Compare(state.SystemVersion, state.SystemVersion); err != nil {
		return result("blocked", "system_unknown")
	}
	var candidates []*Release
	versionOwners := map[string]string{}
	systemBlocked := false
	clientAhead, seenPlatformRelease := source == nil, false
	for index := range p.Releases {
		r := &p.Releases[index]
		if r.Platform != c.Platform || r.Arch != c.Arch || revoked[r.ID] || !channelAllows(c.Channel, r.Version) {
			continue
		}
		precedenceVersion := strings.SplitN(r.Version, "+", 2)[0]
		if owner, found := versionOwners[precedenceVersion]; found && owner != r.ID {
			return result("blocked", "version_conflict")
		}
		versionOwners[precedenceVersion] = r.ID
		order, _ := releaseversion.Compare(r.Version, c.Version)
		seenPlatformRelease = true
		if order >= 0 {
			clientAhead = false
		}
		if order == 0 && r.ID != c.ReleaseID {
			return result("blocked", "version_conflict")
		}
		if order <= 0 || r.SigningIdentity != c.SigningIdentity {
			continue
		}
		if interactive && isPrerelease(r.Version) && (!state.DeveloperMode || !channelAllows("tag", r.Version)) {
			continue
		}
		osOrder, _ := releaseversion.Compare(state.SystemVersion, r.MinimumSystemVersion)
		if osOrder < 0 {
			systemBlocked = true
			continue
		}
		candidates = append(candidates, r)
	}
	if len(candidates) == 0 {
		if systemBlocked {
			return result("unsupported_system", "system_version")
		}
		if clientAhead && seenPlatformRelease {
			return result("up_to_date", "client_ahead")
		}
		return result("up_to_date", "no_newer_compatible_release")
	}
	// Migration prerequisites matter only when there is a newer candidate.
	// A development build ahead of the source must never be sent backwards to
	// an older bootstrap merely because its release ID has not been published.
	if source == nil {
		return result("manual_required", "source_not_published")
	}
	if state.Dirty {
		return result("blocked", "data_dirty")
	}
	if state.DataProfile == "" {
		return result("blocked", "data_unknown")
	}
	sort.Slice(candidates, func(i, j int) bool {
		order, _ := releaseversion.Compare(candidates[i].Version, candidates[j].Version)
		if order == 0 {
			return candidates[i].ID < candidates[j].ID
		}
		return order > 0
	})
	allowed := map[string]bool{}
	for _, r := range candidates {
		allowed[r.ID] = true
	}
	edges := append([]Edge{}, p.Edges...)
	sort.SliceStable(edges, func(i, j int) bool {
		if edges[i].Priority != edges[j].Priority {
			return edges[i].Priority < edges[j].Priority
		}
		return edges[i].TargetID < edges[j].TargetID
	})
	type routeState struct {
		id, profile string
		protocol    int
		route       []string
		first       *Edge
	}
	queue := []routeState{{id: c.ReleaseID, profile: state.DataProfile, protocol: c.UpdaterProtocol}}
	visited := map[string]routeState{c.ReleaseID: queue[0]}
	unknownMigration, componentBlocked, protocolBlocked := false, false, false
	for len(queue) > 0 {
		node := queue[0]
		queue = queue[1:]
		if len(node.route) >= 8 {
			continue
		}
		for index := range edges {
			e := &edges[index]
			if e.SourceID != node.id || !allowed[e.TargetID] {
				continue
			}
			if _, exists := visited[e.TargetID]; exists {
				continue
			}
			if e.MigrationProfile != "same-v1" && !(p.SchemaVersion == 2 && validV2Migration(*e)) {
				unknownMigration = true
				continue
			}
			if e.SourceDataProfiles[0] != node.profile {
				continue
			}
			next := releases[e.TargetID]
			if next.MinUpdaterProtocol > node.protocol || (p.SchemaVersion == 1 && (e.Recovery.HelperProtocolMin > node.protocol || e.Recovery.HelperProtocolMax < node.protocol)) {
				protocolBlocked = true
				continue
			}
			// Future hops are predictions, not installation authorizations. Their
			// actual component/data state is measured again after the next restart.
			if len(node.route) == 0 && p.SchemaVersion == 1 {
				match := true
				for name, identity := range e.RequiredComponents {
					if state.Components[name] != identity {
						match = false
					}
				}
				if !match {
					componentBlocked = true
					continue
				}
			}
			first := node.first
			if first == nil {
				first = e
			}
			path := append(append([]string{}, node.route...), e.TargetID)
			discovered := routeState{id: e.TargetID, profile: e.TargetDataProfile, protocol: next.UpdaterProtocol, route: path, first: first}
			visited[e.TargetID] = discovered
			// A preview is only ever an explicit destination. A client already
			// running a preview can still start a route to a stable release.
			if !interactive || !isPrerelease(next.Version) {
				queue = append(queue, discovered)
			}
		}
	}
	var best *Release
	var stable, previews []ReleaseChoice
	for _, target := range candidates {
		path, ok := visited[target.ID]
		if !ok || (interactive && isPrerelease(target.Version) && len(path.route) != 1) {
			continue
		}
		if best == nil {
			best = target
		}
		if !interactive || !state.DeveloperMode {
			break
		}
		if len(path.route) != 1 {
			continue
		}
		if isPrerelease(target.Version) {
			previews = append(previews, ReleaseChoice{target.ID, target.Version})
		} else {
			stable = append(stable, ReleaseChoice{target.ID, target.Version})
		}
	}
	choices := append(stable, previews...)
	if interactive && state.SelectedReleaseID != "" {
		if !state.DeveloperMode {
			return result("blocked", "offer_changed")
		}
		selected, ok := visited[state.SelectedReleaseID]
		if !ok || len(selected.route) != 1 {
			return result("blocked", "offer_changed")
		}
		best = releases[selected.id]
		choices = nil
	} else if len(previews) > 0 || len(stable) > 1 {
		best = releases[choices[0].ID]
	} else {
		choices = nil
	}
	if best != nil {
		route := visited[best.ID]
		status := "direct"
		if len(route.route) > 1 {
			status = "bridge"
		}
		return Decision{Status: status, Reason: "compatible", Route: route.route, Next: releases[route.route[0]], Source: source, Edge: route.first, TargetVersion: best.Version, Choices: choices}
	}
	if componentBlocked {
		return result("blocked", "component_mismatch")
	}
	if unknownMigration {
		return result("manual_required", "migration_profile")
	}
	if protocolBlocked {
		return result("manual_required", "updater_protocol")
	}
	return result("manual_required", "no_compatible_path")
}
