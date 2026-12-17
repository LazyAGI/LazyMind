package desktopupdate

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/releaseversion"
)

func publishedRAGState(r Release, profile string, class ComponentSourceClass) LocalState {
	meta := ComponentDescriptor{ID: "rag", Revision: class.Tag, SHA256: class.Tag, Tag: class.Tag,
		Platform: r.Platform, Arch: r.Arch, BaseFingerprint: class.BaseFingerprint,
		PythonABI: class.PythonABI, Packages: class.Packages}
	return LocalState{DataProfile: profile, Components: map[string]string{"rag": meta.Revision},
		ComponentMetadata: map[string]ComponentDescriptor{"rag": meta}}
}

// ValidateWindowsTrialRoutes checks that the installed updater selects the new
// Windows trial release directly for every supported historical source.
func ValidateWindowsTrialRoutes(p Policy, config Config, minimumSourceVersion string) error {
	targetIndex := slices.IndexFunc(p.Releases, func(r Release) bool { return r.ID == config.ReleaseID })
	if config.Mode != "windows-policy" || p.SchemaVersion != 2 || targetIndex < 0 {
		return fmt.Errorf("Windows trial route checks require a Windows policy target")
	}
	target := p.Releases[targetIndex]
	var sources []Release
	systems := map[string]bool{target.MinimumSystemVersion: true}
	for _, r := range p.Releases {
		if r.ID == target.ID || r.Platform != target.Platform || r.Arch != target.Arch ||
			r.SigningIdentity != target.SigningIdentity || r.UpdaterProtocol != target.UpdaterProtocol || slices.Contains(p.Revoked, r.ID) {
			continue
		}
		order, err := releaseversion.Compare(r.Version, minimumSourceVersion)
		if err != nil {
			return err
		}
		if order >= 0 {
			sources = append(sources, r)
			systems[r.MinimumSystemVersion] = true
		}
	}
	if len(sources) == 0 {
		return fmt.Errorf("Windows trial source history is empty")
	}
	for _, source := range sources {
		client := config
		client.ReleaseID, client.Version = source.ID, source.Version
		states := map[string]LocalState{}
		for _, edge := range p.Edges {
			if edge.SourceID != source.ID {
				continue
			}
			profile := edge.SourceDataProfiles[0]
			states[profile] = LocalState{DataProfile: profile}
			for _, class := range edge.ComponentTransitions["rag"].SourceClasses {
				encoded, err := json.Marshal(class)
				if err != nil {
					return err
				}
				states[profile+"\x00"+string(encoded)] = publishedRAGState(source, profile, class)
			}
		}
		if len(states) == 0 {
			return fmt.Errorf("Windows trial source %s has no verified upgrade route", source.ID)
		}
		for system := range systems {
			currentOrder, _ := releaseversion.Compare(system, source.MinimumSystemVersion)
			targetOrder, _ := releaseversion.Compare(system, target.MinimumSystemVersion)
			if currentOrder < 0 || targetOrder < 0 {
				continue
			}
			for _, state := range states {
				state.SystemVersion = system
				decision := decide(p, client, state)
				if decision.Next == nil || decision.Next.ID != target.ID || len(decision.Route) != 1 {
					return fmt.Errorf("Windows trial source %s has no direct route to %s on Windows %s", source.ID, target.ID, system)
				}
			}
		}
	}
	return nil
}

// CompactPublicationHistory is used only when extending verified v2 history.
// New evidence must reach the ordinary signer in full, including any invalid
// edge it must reject. Releases, revocations and repair contracts stay intact.
func CompactPublicationHistory(p Policy, historicalEdges int) (Policy, error) {
	payload, err := json.Marshal(p)
	if err != nil {
		return p, err
	}
	// The outer JSON contains base64 strings and an identifier of at most 128 bytes.
	const header = len(`{"keyId":"","payload":"","signature":""}`) + 128
	if len(p.Edges) <= 2048 && header+base64.StdEncoding.EncodedLen(ed25519.SignatureSize)+base64.StdEncoding.EncodedLen(len(payload)) <= MaxEnvelopeBytes {
		return p, nil
	}
	if p.SchemaVersion != 2 || p.MinUpdaterProtocol > 2 || len(p.Releases) > 512 || historicalEdges <= 0 || historicalEdges > len(p.Edges) {
		return p, nil
	}
	type platform struct{ os, arch, signer string }
	systems := map[platform]map[string]bool{}
	releases := map[string]Release{}
	for _, r := range p.Releases {
		releases[r.ID] = r
		k := platform{r.Platform, r.Arch, r.SigningIdentity}
		if systems[k] == nil {
			systems[k] = map[string]bool{}
		}
		systems[k][r.MinimumSystemVersion] = true
	}
	type sourceProfile struct{ source, profile string }
	classes := map[sourceProfile]map[string]ComponentSourceClass{}
	for _, e := range p.Edges {
		// Only v2 edges with one exact source profile and the known component predicate
		// have the finite set of client input classes enumerated below.
		rag, ok := e.ComponentTransitions["rag"]
		source, target := releases[e.SourceID], releases[e.TargetID]
		if !ok || len(e.ComponentTransitions) != 1 || !validV2Migration(e) || len(e.RequiredComponents) != 0 ||
			source.ID == "" || target.ID == "" || source.Platform != target.Platform || source.Arch != target.Arch || source.SigningIdentity != target.SigningIdentity {
			return p, nil
		}
		k := sourceProfile{e.SourceID, e.SourceDataProfiles[0]}
		if classes[k] == nil {
			classes[k] = map[string]ComponentSourceClass{}
		}
		for _, class := range rag.SourceClasses {
			encoded, err := json.Marshal(class)
			if err != nil {
				return p, err
			}
			classes[k][string(encoded)] = class
		}
	}
	type observation struct {
		config         Config
		state          LocalState
		status, reason string
		route          []string
	}
	var observations []observation
	type pair struct{ from, to string }
	used := map[pair]bool{}
	// Each decide call may visit all releases and scan all edges per visit.
	// If proving equivalence would be too expensive, keep the input unchanged.
	// The signer applies the actual wire limits; no fallback weakens support.
	const maxEdgeVisits = 100_000_000
	maxObservations := maxEdgeVisits / max(1, len(p.Releases)) / max(1, len(p.Edges))
	for k, accepted := range classes {
		r := releases[k.source]
		cfg := Config{ReleaseID: r.ID, Version: r.Version, Platform: r.Platform, Arch: r.Arch,
			SigningIdentity: r.SigningIdentity, Channel: p.Channel, UpdaterProtocol: 2}
		thresholds := systems[platform{r.Platform, r.Arch, r.SigningIdentity}]
		if (len(accepted)+2)*len(thresholds) > maxObservations-len(observations) {
			return p, nil
		}
		// Valid installations without RAG match every transition. Any malformed
		// inventory or unlisted RAG class fails every first-hop component check.
		states := []LocalState{{DataProfile: k.profile}, {DataProfile: k.profile, Components: map[string]string{"rag": ""}}}
		for _, class := range accepted {
			states = append(states, publishedRAGState(r, k.profile, class))
		}
		for _, state := range states {
			for version := range thresholds {
				state.SystemVersion = version
				result := decideRoute(p, cfg, state, p.Audience == "official")
				observations = append(observations, observation{cfg, state, result.Status, result.Reason, result.Route})
				from := r.ID
				for _, to := range result.Route {
					used[pair{from, to}] = true
					from = to
				}
			}
		}
	}
	reduced := p
	reduced.Edges = make([]Edge, 0, len(used)+len(p.Edges)-historicalEdges)
	for i, e := range p.Edges {
		// Keep direct preview choices even when a newer stable version wins.
		if i >= historicalEdges || used[pair{e.SourceID, e.TargetID}] || (p.Audience == "official" && isPrerelease(releases[e.TargetID].Version)) {
			reduced.Edges = append(reduced.Edges, e)
		}
	}
	if len(reduced.Edges) == len(p.Edges) {
		return p, nil
	}
	// Unknown sources, dirty/unknown data, and OS versions below the first
	// threshold have edge-independent outcomes. An unlisted nonempty profile
	// cannot traverse a v2 edge. For all remaining cases, use the real client.
	for _, before := range observations {
		after := decideRoute(reduced, before.config, before.state, p.Audience == "official")
		if after.Status != before.status || after.Reason != before.reason || !slices.Equal(after.Route, before.route) {
			return p, nil
		}
	}
	return reduced, nil
}
