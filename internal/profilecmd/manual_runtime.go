package profilecmd

import (
	"context"
	"encoding/hex"
	"io"
	"strings"

	"github.com/wellboard/wellboard/internal/geodata"
	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/model"
)

func manualRuntimeCLI(args []string, out io.Writer) int {
	refs := manualGeoReferences(args)
	if refs == nil {
		return manualInspectStopCLI(nil, out, nil)
	}
	return manualInspectStopCLI(args[:1], out, func(ctx context.Context, id string) (migration.ManualStopReport, error) {
		return inspectStopWithGeo(ctx, id, refs, runtimeIPTags)
	})
}

func manualGeoReferences(args []string) []string {
	if len(args) < 2 || len(args) > 5 || !validWatchID(args[0]) {
		return nil
	}
	seen := map[string]bool{}
	var refs []string
	for _, arg := range args[1:] {
		digest, ok := strings.CutPrefix(arg, "--geoip-sha256=")
		if !ok || len(digest) != 64 || strings.ToLower(digest) != digest || seen[digest] {
			return nil
		}
		if _, err := hex.DecodeString(digest); err != nil {
			return nil
		}
		seen[digest] = true
		refs = append(refs, digest)
	}
	return refs
}

func runtimeIPTags(data []byte, profile model.Profile) int {
	ips, _ := categoryTags(profile)
	if len(ips) == 0 || geodata.VisitIPMatchers(data, categoryNames(ips), nil) != nil {
		return 0
	}
	return len(ips)
}
