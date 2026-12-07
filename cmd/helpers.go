package cmd

import "github.com/nlewo/comin/pkg/protobuf"

// getGitFromGeneration safely extracts a Git source, returning an empty Git if absent.
func getGitFromGeneration(g *protobuf.Generation) *protobuf.Git {
	if g != nil && g.Source != nil {
		if git := g.Source.GetGit(); git != nil {
			return git
		}
	}
	return &protobuf.Git{}
}

func generationDisplayRef(g *protobuf.Generation) string {
	if g == nil || g.Source == nil {
		return ""
	}
	if pin := g.Source.GetNiks3(); pin != nil {
		if pin.Name != "" {
			return pin.Name
		}
		return pin.StorePath
	}
	git := getGitFromGeneration(g)
	if git.SelectedRemoteName == "" && git.SelectedBranchName == "" {
		return git.SelectedCommitId
	}
	return git.SelectedRemoteName + "/" + git.SelectedBranchName
}
