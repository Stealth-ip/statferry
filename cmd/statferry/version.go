package main

import "runtime/debug"

// buildRevision is set by the Docker build from the exact CI source
// revision. It is deliberately not a runtime environment variable or a
// release tag: several tags may refer to the same immutable image.
var buildRevision string

func runningVersion() string {
	info, _ := debug.ReadBuildInfo()
	return versionFromBuildInfo(buildRevision, info)
}

func versionFromBuildInfo(revision string, info *debug.BuildInfo) string {
	if validGitRevision(revision) {
		return "sha-" + revision
	}
	// A native Go build can include VCS metadata. Never describe a modified
	// source tree as the precise committed source.
	if info != nil {
		var vcs, commit, modified string
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs":
				vcs = setting.Value
			case "vcs.revision":
				commit = setting.Value
			case "vcs.modified":
				modified = setting.Value
			}
		}
		if vcs == "git" && validGitRevision(commit) {
			switch modified {
			case "false":
				return "sha-" + commit
			case "true":
				return "sha-" + commit + "-dirty"
			}
		}
	}
	return "dev"
}

func validGitRevision(revision string) bool {
	if len(revision) != 40 {
		return false
	}
	for _, c := range revision {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
