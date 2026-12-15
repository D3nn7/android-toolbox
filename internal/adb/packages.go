package adb

import (
	"context"
	"errors"
	"sort"
	"strings"
)

// ListPackages lists the package names installed on the device, sorted
// case-insensitively: just the apps the user installed (`pm list packages
// -3`), or - with includeSystem - every package, system apps included.
func (c *Client) ListPackages(ctx context.Context, serial string, includeSystem bool) ([]string, error) {
	cmd := "pm list packages"
	if !includeSystem {
		cmd += " -3"
	}
	out, err := c.Shell(ctx, serial, cmd)
	if err != nil {
		// Same as ListDir: what adb itself said ("error: device offline") is
		// the useful part, not the command line Client.Run's error embeds.
		if msg := strings.Join(strings.Fields(out), " "); msg != "" {
			return nil, errors.New(msg)
		}
		return nil, err
	}
	return parsePackageList(out)
}

// parsePackageList turns `pm list packages` output ("package:com.foo", one per
// line) into sorted, de-duplicated names. Lines that aren't package lines are
// ignored; if that leaves nothing but such text - "error: device offline",
// or the exception pm prints when the package service is unavailable - that
// text is the error, rather than reporting "no apps".
func parsePackageList(out string) ([]string, error) {
	seen := make(map[string]bool)
	var names, unrecognized []string
	for _, line := range strings.Split(out, "\n") {
		// adb on older devices turns the shell's \n into \r\n.
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		rest, ok := strings.CutPrefix(line, "package:")
		if !ok {
			unrecognized = append(unrecognized, line)
			continue
		}
		// With -f the line is "package:<apk path>=<name>".
		if i := strings.LastIndex(rest, "="); i >= 0 {
			rest = rest[i+1:]
		}
		if rest != "" && !seen[rest] {
			seen[rest] = true
			names = append(names, rest)
		}
	}
	if len(names) == 0 && len(unrecognized) > 0 {
		return nil, errors.New(strings.Join(unrecognized, " "))
	}
	sort.Slice(names, func(i, j int) bool {
		li, lj := strings.ToLower(names[i]), strings.ToLower(names[j])
		if li != lj {
			return li < lj
		}
		return names[i] < names[j]
	})
	return names, nil
}
