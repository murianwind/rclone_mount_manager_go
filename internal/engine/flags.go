package engine

import (
	"regexp"
	"strings"
)

// chunkSepRe splits raw extra flags into chunks: one per ';' or line.
var chunkSepRe = regexp.MustCompile(`[;\n]+`)

// tokenRe finds each whitespace-separated token with its position, so a
// flag's value can be cut out of the chunk with its inner spaces intact.
var tokenRe = regexp.MustCompile(`\S+`)

// shortFlagRe matches a short flag token such as -v, -vv or -P (optionally
// with "=value"). Longer single-dash words (a value like "-Folder") are
// not treated as flags.
var shortFlagRe = regexp.MustCompile(`^-[A-Za-z]{1,3}(=.*)?$`)

// NormalizeFlags normalizes a raw extra-flags string into the canonical
// semicolon-separated, "--flag=value" form used for storage. Tokens that
// aren't part of any flag are dropped; use ParseExtraFlags to find them.
func NormalizeFlags(extra string) string {
	normalized, _ := ParseExtraFlags(extra)
	return normalized
}

// ParseExtraFlags normalizes a raw extra-flags string and reports the
// tokens it couldn't place under a flag.
//
// Accepted input forms (all of these normalize the same way):
//
//	--flag=value;--flag2 value2
//	--flag value\n--flag2=value2
//	--flag1 --flag2 --flag3 value
//
// Output form: --flag=value;--flag2=value2;--flag3
//   - flags are separated by semicolons (safe even if a value contains spaces)
//   - a new flag starts only at a token that begins with "--", or at a
//     short flag token (-v, -vv); a "--" inside a value doesn't split it
//   - "--flag value with spaces" becomes "--flag=value with spaces": the
//     whole rest after the first space is the value
//   - flags with no value, and short flags, are kept as they are
//
// unsupported lists, in order, any token that came before the first flag
// of its chunk — text rclone would not understand as a flag.
func ParseExtraFlags(extra string) (normalized string, unsupported []string) {
	var flags []string
	for _, chunk := range chunkSepRe.Split(extra, -1) {
		chunkFlags, stray := splitChunkFlags(chunk)
		flags = append(flags, chunkFlags...)
		unsupported = append(unsupported, stray...)
	}
	return strings.Join(flags, ";"), unsupported
}

// splitChunkFlags splits one chunk into normalized flags, returning the
// tokens before the first flag separately.
func splitChunkFlags(chunk string) (flags, stray []string) {
	locs := tokenRe.FindAllStringIndex(chunk, -1)
	var starts []int // indexes into locs where a flag begins
	for i, loc := range locs {
		if isFlagToken(chunk[loc[0]:loc[1]]) {
			starts = append(starts, i)
		}
	}
	firstFlag := len(locs)
	if len(starts) > 0 {
		firstFlag = starts[0]
	}
	for _, loc := range locs[:firstFlag] {
		stray = append(stray, chunk[loc[0]:loc[1]])
	}
	for n, i := range starts {
		last := len(locs) - 1
		if n+1 < len(starts) {
			last = starts[n+1] - 1
		}
		flags = append(flags, normalizeFlag(chunk[locs[i][0]:locs[last][1]]))
	}
	return flags, stray
}

func isFlagToken(tok string) bool {
	return (strings.HasPrefix(tok, "--") && len(tok) > 2) || shortFlagRe.MatchString(tok)
}

// normalizeFlag turns "--name value with spaces" into
// "--name=value with spaces". A flag whose name token already carries
// "=" is kept as written.
func normalizeFlag(segment string) string {
	i := strings.IndexAny(segment, " \t")
	if i < 0 || strings.Contains(segment[:i], "=") {
		return segment
	}
	return segment[:i] + "=" + strings.TrimSpace(segment[i+1:])
}
