package speech

import (
	"runtime"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/pinned"
)

const ModelSupertonic = "supertonic"

var voiceLanguages = strings.Fields("en ko ja ar bg cs da de el es et fi fr hi hr hu id it lt lv nl pl pt ro ru sk sl sv tr uk vi")

const modelDir = "sherpa-onnx-supertonic-3-tts-int8-2026-05-11"

var modelFiles = []string{
	"text_encoder.int8.onnx", "duration_predictor.int8.onnx", "vector_estimator.int8.onnx", "vocoder.int8.onnx",
	"tts.json", "unicode_indexer.bin", "voice.bin", "LICENSE",
}

type Credit struct {
	Name       string `json:"name"`
	By         string `json:"by"`
	URL        string `json:"url"`
	Licence    string `json:"licence"`
	LicenceURL string `json:"licence_url"`
	Note       string `json:"note,omitempty"`
}

var credits = []Credit{
	{
		Name: "Supertonic 3", By: "Supertone Inc.", URL: "https://huggingface.co/Supertone/supertonic-3",
		Licence: "OpenRAIL-M", LicenceURL: "https://huggingface.co/Supertone/supertonic-3/blob/main/LICENSE",
		Note: "Speech synthesis in 31 languages. The int8 ONNX export that the sherpa-onnx project publishes; its licence limits some uses, which are the operator's to check.",
	},
	{
		Name: "sherpa-onnx", By: "the k2-fsa project", URL: "https://github.com/k2-fsa/sherpa-onnx",
		Licence: "Apache-2.0", LicenceURL: "https://www.apache.org/licenses/LICENSE-2.0",
		Note: "Runs the local voice, with ONNX Runtime (Microsoft, MIT).",
	},
}

func platform() string { return runtime.GOOS + "/" + runtime.GOARCH }

var githubAssets = []string{"release-assets.githubusercontent.com"}

func cAPILib(platform string) string {
	if strings.HasPrefix(platform, "darwin/") {
		return "libsherpa-onnx-c-api.dylib"
	}
	return "libsherpa-onnx-c-api.so"
}

func sherpaRuntime(asset, sha string, size int64, lib, platform string) pinned.File {
	cAPI := cAPILib(platform)
	return pinned.File{
		URL:    "https://github.com/k2-fsa/sherpa-onnx/releases/download/v2.0.2/sherpa-onnx-v2.0.2-" + asset + ".tar.bz2",
		SHA256: sha, Size: size, Hosts: githubAssets,
		Members: map[string]string{
			"bin/sherpa-onnx-offline-tts": "bin/sherpa-onnx-offline-tts",
			"lib/" + lib:                  "lib/" + lib,
			"lib/" + cAPI:                 "lib/" + cAPI,
		},
	}
}

func supertonicModel() pinned.File {
	members := map[string]string{}
	for _, name := range modelFiles {
		members[name] = name
	}
	return pinned.File{
		URL:    "https://github.com/k2-fsa/sherpa-onnx/releases/download/tts-models/" + modelDir + ".tar.bz2",
		SHA256: "82fa96f91c4ef8abaae3a14a3f4153facf88bed821d1f7331cec2700f432c427", Size: 128774318,
		Hosts: githubAssets, Members: members,
	}
}

var runtimes = map[string]pinned.File{
	"linux/amd64":  sherpaRuntime("linux-x64-shared", "e7f65778bfb891ec98db56c2cfc37b968d7f56e57271986a8dd2cd0c21d002c9", 29913621, "libonnxruntime.so", "linux/amd64"),
	"linux/arm64":  sherpaRuntime("linux-aarch64-shared-cpu", "5c715c43c8b2a9e591a7146f6a397419780dc2af78921ed9d36d993333317d43", 29462814, "libonnxruntime.so", "linux/arm64"),
	"darwin/arm64": sherpaRuntime("osx-arm64-shared", "d16db82a234e5bf3b96ed39b52b00b34c36aa7f007ba4731bbba00e6efe368e7", 21871542, "libonnxruntime.dylib", "darwin/arm64"),
}

func filesFor(platform string) []pinned.File {
	rt, ok := runtimes[platform]
	if !ok {
		return nil
	}
	return []pinned.File{rt, supertonicModel()}
}

func voiceLanguage(tag string) (string, bool) {
	primary, _, _ := strings.Cut(strings.ToLower(tag), "-")
	if primary == "" {
		primary = "en"
	}
	return primary, slices.Contains(voiceLanguages, primary)
}
