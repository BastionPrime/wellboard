package templates

import "embed"

//go:embed providers/ads.yaml providers/ai.yaml providers/dev.yaml providers/messengers.yaml providers/streaming.yaml
var bundled embed.FS

func Provider104(name string) ([]byte, error) {
	return bundled.ReadFile("providers/" + name + ".yaml")
}
