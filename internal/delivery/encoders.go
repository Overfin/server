package delivery

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// RequiredEncoders are the encoders Overfin asks its ffmpeg for on the
// processor, sorted: its audio codecs' (libfdk_aac for AAC) and its
// video codecs'. A GPU's (NVENC, VA-API) depend on the control panel's
// choice, and aren't among them.
func RequiredEncoders() []string {
	all := slices.Collect(maps.Values(audioEncoders))
	all = append(all, slices.Collect(maps.Values(softwareVideoEncoders))...)
	slices.Sort(all)
	return slices.Compact(all)
}

// encodersWait bounds ffmpeg's listing of its encoders.
const encodersWait = 10 * time.Second

// MissingEncoders are the RequiredEncoders ffmpeg (its path) lacks, from
// its own list (ffmpeg -encoders): every run asking one of them fails.
func MissingEncoders(ctx context.Context, ffmpeg string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, encodersWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-nostdin", "-loglevel", "error", "-encoders")
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("delivery: ffmpeg's encoders couldn't be listed: %w", err)
	}
	have := encodersListed(out)
	if len(have) == 0 {
		return nil, fmt.Errorf("delivery: ffmpeg listed no encoders")
	}
	var missing []string
	for _, e := range RequiredEncoders() {
		if !have[e] {
			missing = append(missing, e)
		}
	}
	return missing, nil
}

// encodersListed are the names in ffmpeg -encoders' list: each line
// after the " ------" one, its flags ("A....D") then its name.
func encodersListed(out []byte) map[string]bool {
	have := map[string]bool{}
	listed := false
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		switch {
		case len(f) == 1 && strings.HasPrefix(f[0], "---"):
			listed = true
		case listed && len(f) >= 2 && len(f[0]) == 6:
			have[f[1]] = true
		}
	}
	return have
}
