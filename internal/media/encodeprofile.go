package media

import (
	"fmt"
	"strconv"
	"strings"
)

// EncodeProfile is how a finished video is encoded, the way video sites deliver: one capped
// quality encode (a CRF target with a maxrate ceiling), so a busy phone clip cannot balloon the
// file while a calm one stays small. marketflow-api sends it from service_config media.encode
// (tenant over platform); a missing or bad value keeps the default here.
//
// The defaults were measured on 2026-11-30 against a lossless reference of a 20 Mbps 1080p phone
// clip: veryfast CRF 21 (the old setting) gave 13.1 MB at VMAF 97.7; fast CRF 22 with an 8 Mbps
// cap gives 8.2 MB at VMAF 94.8 in the same CPU time (medium: 95.8, about 40% slower).
type EncodeProfile struct {
	Preset      string `json:"preset,omitempty"`       // x264 preset for delivered files
	CRF         int    `json:"crf,omitempty"`          // quality target for delivered files
	MaxrateKbps int    `json:"maxrate_kbps,omitempty"` // ceiling at 1080p, scaled by picture size
	AudioKbps   int    `json:"audio_kbps,omitempty"`   // AAC bitrate
	GOPSeconds  int    `json:"gop_seconds,omitempty"`  // keyframe distance
	// SceneCRF is the quality of the scene pieces joined into an ad. They are temporary and
	// encoded again, so they are kept near lossless to lose quality only once.
	SceneCRF int `json:"scene_crf,omitempty"`
}

const (
	refPixels        = 1920 * 1080
	minMaxrateKbps   = 1500
	scenePreset      = "veryfast"
	defaultAudioRate = "48000"
)

var allowedPresets = map[string]bool{
	"ultrafast": true, "superfast": true, "veryfast": true, "faster": true,
	"fast": true, "medium": true, "slow": true,
}

// DefaultEncodeProfile is the measured delivery profile.
func DefaultEncodeProfile() EncodeProfile {
	return EncodeProfile{Preset: "fast", CRF: 22, MaxrateKbps: 8000, AudioKbps: 128, GOPSeconds: 2, SceneCRF: 17}
}

// With overlays the set values of o that are in range; anything else keeps p's value.
func (p EncodeProfile) With(o *EncodeProfile) EncodeProfile {
	if o == nil {
		return p
	}
	if allowedPresets[o.Preset] {
		p.Preset = o.Preset
	}
	if o.CRF >= 16 && o.CRF <= 32 {
		p.CRF = o.CRF
	}
	if o.MaxrateKbps >= minMaxrateKbps && o.MaxrateKbps <= 50000 {
		p.MaxrateKbps = o.MaxrateKbps
	}
	if o.AudioKbps >= 64 && o.AudioKbps <= 320 {
		p.AudioKbps = o.AudioKbps
	}
	if o.GOPSeconds >= 1 && o.GOPSeconds <= 10 {
		p.GOPSeconds = o.GOPSeconds
	}
	if o.SceneCRF >= 12 && o.SceneCRF <= 24 {
		p.SceneCRF = o.SceneCRF
	}
	return p
}

// maxrate is the ceiling for a w x h picture: the 1080p ceiling scaled by pixel count, never
// under the floor.
func (p EncodeProfile) maxrate(w, h int) int {
	r := p.MaxrateKbps
	if w > 0 && h > 0 {
		r = int(float64(p.MaxrateKbps) * float64(w*h) / refPixels)
	}
	if r < minMaxrateKbps {
		r = minMaxrateKbps
	}
	return r
}

func threadArgs(threads int) []string {
	if threads <= 0 {
		return nil
	}
	return []string{"-threads", strconv.Itoa(threads)}
}

// VideoArgs are the encoder arguments of a delivered w x h file at fps.
func (p EncodeProfile) VideoArgs(w, h, fps, threads int) []string {
	rate := p.maxrate(w, h)
	args := []string{"-c:v", "libx264", "-preset", p.Preset, "-crf", strconv.Itoa(p.CRF),
		"-maxrate", fmt.Sprintf("%dk", rate), "-bufsize", fmt.Sprintf("%dk", 2*rate),
		"-profile:v", "high", "-g", strconv.Itoa(p.GOPSeconds * fps), "-pix_fmt", "yuv420p"}
	return append(args, threadArgs(threads)...)
}

// SceneArgs are the encoder arguments of a temporary scene piece.
func (p EncodeProfile) SceneArgs(fps, threads int) []string {
	args := []string{"-c:v", "libx264", "-preset", scenePreset, "-crf", strconv.Itoa(p.SceneCRF), "-r", strconv.Itoa(fps)}
	return append(args, threadArgs(threads)...)
}

// AudioArgs are the AAC arguments of a delivered file.
func (p EncodeProfile) AudioArgs() []string {
	return []string{"-c:a", "aac", "-b:a", fmt.Sprintf("%dk", p.AudioKbps), "-ar", defaultAudioRate}
}

// EncodeThreadsFromEnv reads MF_MEDIA_FFMPEG_THREADS, the encoder threads per ffmpeg run on
// this pod (0 or unset leaves ffmpeg's own choice). The pod's CPU limit is small, so a value
// keeps several jobs from fighting over it. A bad value is an error and means 0.
func EncodeThreadsFromEnv(getenv func(string) string) (int, error) {
	v := strings.TrimSpace(getenv("MF_MEDIA_FFMPEG_THREADS"))
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > 16 {
		return 0, fmt.Errorf("MF_MEDIA_FFMPEG_THREADS must be 0 to 16")
	}
	return n, nil
}
