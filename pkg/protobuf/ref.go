package protobuf

import "fmt"

// GenerationRefID returns a short operator-facing reference for a Generation
// source (git remote/branch/commit or niks3 remote/store path).
func GenerationRefID(g *Generation) string {
	if g == nil || g.Source == nil {
		return ""
	}
	if pin := g.Source.GetNiks3(); pin != nil {
		if pin.Name != "" && pin.StorePath != "" {
			return fmt.Sprintf("%s/%s", pin.Name, pin.StorePath)
		}
		if pin.StorePath != "" {
			return pin.StorePath
		}
		return pin.Name
	}
	if git := g.Source.GetGit(); git != nil {
		return fmt.Sprintf("%s/%s/%s", git.SelectedRemoteName, git.SelectedBranchName, git.SelectedCommitId)
	}
	return ""
}

// GenerationMetricRef returns a stable metric label value for a Generation.
func GenerationMetricRef(g *Generation) string {
	if g == nil || g.Source == nil {
		return ""
	}
	if pin := g.Source.GetNiks3(); pin != nil {
		if pin.StorePath != "" {
			return pin.StorePath
		}
		return pin.Name
	}
	if git := g.Source.GetGit(); git != nil {
		return git.SelectedCommitId
	}
	return ""
}
