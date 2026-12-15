package engine

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// SHA256SumsAssetName is the checksum file a release carries next to its
// downloads, in sha256sum's "<hash>  <file name>" format. Both the
// wiserain rclone releases and this app's own releases publish one, and
// nothing downloaded from a release is installed unless its hash is
// listed there and matches.
const SHA256SumsAssetName = "SHA256SUMS"

// maxSHA256SumsBytes caps the checksum file download. A listing is a few
// lines (wiserain's has 33, about 3KB), so 1MB is far more than enough
// and keeps it from sharing the release zip's much larger limit. It's a
// var (not a const) only so tests can lower it.
var maxSHA256SumsBytes int64 = 1 << 20

// parseSHA256Sums reads a sha256sum listing into a file name → lower-case
// hex hash map. It accepts text mode ("hash  name") and binary mode
// ("hash *name") lines and skips blank lines. Any other line, or a name
// listed twice with different hashes, is an error: a listing we can't
// read in full is not one we should trust in part.
func parseSHA256Sums(data []byte) (map[string]string, error) {
	sums := make(map[string]string)
	sc := bufio.NewScanner(bytes.NewReader(data))
	for lineNo := 1; sc.Scan(); lineNo++ {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		hash, name, ok := splitSHA256Line(line)
		if !ok {
			return nil, fmt.Errorf("%s line %d is not a valid checksum line", SHA256SumsAssetName, lineNo)
		}
		if prev, dup := sums[name]; dup && prev != hash {
			return nil, fmt.Errorf("%s lists %s twice with different hashes", SHA256SumsAssetName, name)
		}
		sums[name] = hash
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return sums, nil
}

// splitSHA256Line splits one sha256sum line into its lower-case hash and
// file name.
func splitSHA256Line(line string) (hash, name string, ok bool) {
	if len(line) < sha256.Size*2+2 {
		return "", "", false
	}
	hash = strings.ToLower(line[:sha256.Size*2])
	if _, err := hex.DecodeString(hash); err != nil {
		return "", "", false
	}
	sep := line[sha256.Size*2 : sha256.Size*2+2]
	if sep != "  " && sep != " *" {
		return "", "", false
	}
	name = line[sha256.Size*2+2:]
	if name == "" {
		return "", "", false
	}
	return hash, name, true
}

// verifySHA256 checks that data's SHA-256 is the hash sums lists for name.
func verifySHA256(data, sums []byte, name string) error {
	listed, err := parseSHA256Sums(sums)
	if err != nil {
		return err
	}
	want, ok := listed[name]
	if !ok {
		return fmt.Errorf("%s has no checksum for %s", SHA256SumsAssetName, name)
	}
	got := sha256.Sum256(data)
	if hex.EncodeToString(got[:]) != want {
		return fmt.Errorf("checksum mismatch for %s: the download does not match %s", name, SHA256SumsAssetName)
	}
	return nil
}

// downloadVerified downloads url and returns its bytes only if their
// SHA-256 matches the entry for name in the SHA256SUMS file at sumsURL.
// The checksum file is fetched first, so a release without one fails
// before the (much larger) download starts.
func downloadVerified(client *http.Client, url, sumsURL, name string) ([]byte, error) {
	if sumsURL == "" {
		return nil, errors.New("the release has no " + SHA256SumsAssetName + " file, so the download can't be verified")
	}
	sums, err := httpGetBytesLimited(client, sumsURL, maxSHA256SumsBytes)
	if err != nil {
		return nil, fmt.Errorf("could not download %s: %w", SHA256SumsAssetName, err)
	}
	data, err := httpGetBytes(client, url)
	if err != nil {
		return nil, err
	}
	if err := verifySHA256(data, sums, name); err != nil {
		return nil, err
	}
	return data, nil
}
