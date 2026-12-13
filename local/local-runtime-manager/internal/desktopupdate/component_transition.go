package desktopupdate

import "slices"

func UpdateComponentIDs() []string { return []string{"rag", "cluster"} }

func IsUpdateComponent(id string) bool { return slices.Contains(UpdateComponentIDs(), id) }

func ValidUpdateComponent(meta ComponentDescriptor) bool {
	if !IsUpdateComponent(meta.ID) || !digestPattern.MatchString(meta.Revision) || !digestPattern.MatchString(meta.SHA256) ||
		!digestPattern.MatchString(meta.Tag) || !digestPattern.MatchString(meta.BaseFingerprint) || meta.PythonABI == "" || len(meta.Packages) == 0 || len(meta.Packages) > 256 {
		return false
	}
	for name, version := range meta.Packages {
		if name == "" || version == "" {
			return false
		}
	}
	return true
}

func validateComponentTransitions(transitions map[string]ComponentTransition, targetSHA string) error {
	if len(transitions) != 1 {
		return failure("component_contract_invalid", nil)
	}
	rag, ok := transitions["rag"]
	if !ok || rag.TargetComponentsSHA256 != targetSHA || len(rag.SourceClasses) == 0 || len(rag.SourceClasses) > 128 {
		return failure("component_contract_invalid", nil)
	}
	for _, c := range rag.SourceClasses {
		if !digestPattern.MatchString(c.Tag) || !digestPattern.MatchString(c.BaseFingerprint) || c.PythonABI == "" || len(c.Packages) == 0 || len(c.Packages) > 256 {
			return failure("component_contract_invalid", nil)
		}
		for name, version := range c.Packages {
			if name == "" || version == "" {
				return failure("component_contract_invalid", nil)
			}
		}
	}
	return nil
}
