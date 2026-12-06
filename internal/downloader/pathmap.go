package downloader

import (
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"strings"
)

// PathMapping translates a folder as the download client on Host sees it
// (RemotePath) to the same folder as ArrGo sees it (LocalPath), for clients
// running in another container or on another machine.
type PathMapping struct {
	Host       string `json:"host"`
	RemotePath string `json:"remotePath"`
	LocalPath  string `json:"localPath"`
}

// MappingHost returns the lowercase hostname of a client URL or of a bare
// host, with any scheme, port and path removed.
func MappingHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "//" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// isWindowsPath reports a drive-letter path such as C:\Downloads or C:/x.
func isWindowsPath(p string) bool {
	return len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') &&
		((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z'))
}

// cleanRemotePath normalizes a client-side folder: POSIX paths are cleaned,
// Windows paths get backslashes and no trailing separator except at the root.
func cleanRemotePath(p string) string {
	if !isWindowsPath(p) {
		return path.Clean(p)
	}
	p = strings.ReplaceAll(p, "/", `\`)
	for strings.Contains(p, `\\`) {
		p = strings.ReplaceAll(p, `\\`, `\`)
	}
	if len(p) > 3 {
		p = strings.TrimRight(p, `\`)
	}
	return p
}

// NormalizePathMappings validates mappings and returns them cleaned: the host
// reduced to a lowercase hostname, paths without trailing separators.
func NormalizePathMappings(in []PathMapping) ([]PathMapping, error) {
	out := make([]PathMapping, 0, len(in))
	seen := make(map[string]bool, len(in))
	for i, m := range in {
		host := MappingHost(m.Host)
		remote := strings.TrimSpace(m.RemotePath)
		local := strings.TrimSpace(m.LocalPath)
		switch {
		case host == "":
			return nil, fmt.Errorf("mapping %d: host is required", i+1)
		case remote == "" || local == "":
			return nil, fmt.Errorf("mapping %d: remote and local paths are required", i+1)
		case !strings.HasPrefix(remote, "/") && !isWindowsPath(remote):
			return nil, fmt.Errorf("mapping %d: remote path %q must be absolute (/downloads or C:\\Downloads)", i+1, remote)
		case !filepath.IsAbs(local):
			return nil, fmt.Errorf("mapping %d: local path %q must be absolute", i+1, local)
		}
		remote = cleanRemotePath(remote)
		key := host + "\x00" + remote
		if isWindowsPath(remote) {
			key = strings.ToLower(key)
		}
		if seen[key] {
			return nil, fmt.Errorf("mapping %d: %s %s is mapped twice", i+1, host, remote)
		}
		seen[key] = true
		out = append(out, PathMapping{Host: host, RemotePath: remote, LocalPath: filepath.Clean(local)})
	}
	return out, nil
}

// remoteRest returns what follows remote in p when p is remote or lies under
// it, matching whole path components only.
func remoteRest(remote, p string) (string, bool) {
	if isWindowsPath(remote) {
		p = strings.ReplaceAll(p, "/", `\`)
		if len(p) < len(remote) || !strings.EqualFold(p[:len(remote)], remote) {
			return "", false
		}
		rest := p[len(remote):]
		if rest != "" && !strings.HasSuffix(remote, `\`) && rest[0] != '\\' {
			return "", false
		}
		return strings.Trim(strings.ReplaceAll(rest, `\`, "/"), "/"), true
	}
	return pathRest(remote, p)
}

func pathRest(prefix, p string) (string, bool) {
	if !strings.HasPrefix(p, prefix) {
		return "", false
	}
	rest := p[len(prefix):]
	if rest != "" && !strings.HasSuffix(prefix, "/") && rest[0] != '/' {
		return "", false
	}
	return strings.Trim(rest, "/"), true
}

// MapToLocal translates a path reported by the client at clientURL to ArrGo's
// view, using the longest matching remote folder. Unmatched paths come back
// unchanged.
func MapToLocal(mappings []PathMapping, clientURL, p string) string {
	host := MappingHost(clientURL)
	bestLen, out := -1, p
	for _, m := range mappings {
		if p == "" || !strings.EqualFold(m.Host, host) || len(m.RemotePath) <= bestLen {
			continue
		}
		if rest, ok := remoteRest(m.RemotePath, p); ok {
			bestLen = len(m.RemotePath)
			out = filepath.Join(m.LocalPath, filepath.FromSlash(rest))
		}
	}
	return out
}

// MapToRemote is the reverse of MapToLocal: it translates an ArrGo path to
// the folder the client at clientURL must be told.
func MapToRemote(mappings []PathMapping, clientURL, p string) string {
	host := MappingHost(clientURL)
	bestLen, out := -1, p
	for _, m := range mappings {
		if p == "" || !strings.EqualFold(m.Host, host) || len(m.LocalPath) <= bestLen {
			continue
		}
		rest, ok := pathRest(filepath.ToSlash(m.LocalPath), filepath.ToSlash(p))
		if !ok {
			continue
		}
		bestLen = len(m.LocalPath)
		switch {
		case rest == "":
			out = m.RemotePath
		case isWindowsPath(m.RemotePath):
			out = strings.TrimSuffix(m.RemotePath, `\`) + `\` + strings.ReplaceAll(rest, "/", `\`)
		default:
			out = path.Join(m.RemotePath, rest)
		}
	}
	return out
}
