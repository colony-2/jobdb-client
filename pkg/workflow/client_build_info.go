package workflow

import "runtime/debug"

const modulePath = "github.com/colony-2/jobdb-client"

type moduleReplacement struct {
	Path    string
	Version string
}
type clientModuleBuildInfo struct {
	Path        string
	Version     string
	Revision    *string
	Modified    *bool
	Replacement *moduleReplacement
}

func currentClientBuildInfo() clientModuleBuildInfo {
	info, _ := debug.ReadBuildInfo()
	return moduleBuildInfo(info)
}
func moduleBuildInfo(info *debug.BuildInfo) clientModuleBuildInfo {
	out := clientModuleBuildInfo{Path: modulePath, Version: "(devel)"}
	if info == nil {
		return out
	}
	var found *debug.Module
	main := info.Main.Path == modulePath
	if main {
		found = &info.Main
	} else {
		for _, dep := range info.Deps {
			if dep.Path == modulePath {
				found = dep
				break
			}
		}
	}
	if found == nil {
		return out
	}
	if found.Version != "" {
		out.Version = found.Version
	}
	if found.Replace != nil {
		out.Replacement = &moduleReplacement{Path: found.Replace.Path, Version: found.Replace.Version}
		out.Version = "(devel)"
		if found.Replace.Version != "" {
			out.Version = found.Replace.Version
		}
	}
	if main {
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				v := s.Value
				out.Revision = &v
			case "vcs.modified":
				if s.Value == "true" || s.Value == "false" {
					v := s.Value == "true"
					out.Modified = &v
				}
			}
		}
	}
	return out
}
