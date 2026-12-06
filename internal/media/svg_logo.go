package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os/exec"
	"strconv"
	"time"
)

// SVG logos (2026-12-06). Image decoding in Go has no SVG decoder, so a business whose only logo
// was an SVG got no logo on its videos and posters. An SVG is now drawn to a PNG by a local
// command before it is decoded: rsvg-convert (librsvg, in the image) first, then ffmpeg for a
// build that has its SVG decoder. Each try has a short timeout; when neither can draw it the logo
// is skipped as before, never failing a render.

// svgRasterWidth is the width an SVG logo is drawn at: the compositors scale it down.
const svgRasterWidth = 1024

// svgRasterTimeout bounds one drawing command.
const svgRasterTimeout = 10 * time.Second

// maxSVGBytes caps an SVG handed to a drawing command.
const maxSVGBytes = 2 << 20

// errNoSVGRasteriser is returned when no command could draw the SVG.
var errNoSVGRasteriser = errors.New("media: the SVG logo could not be drawn")

// svgRasterisers are the drawing commands in order; tests replace them.
var svgRasterisers = []func(ctx context.Context, svg []byte, width int) ([]byte, error){
	rsvgConvert, ffmpegSVG,
}

// isSVG reports whether a downloaded file is an SVG: its content type, or an <svg element near
// the start of the text.
func isSVG(contentType string, head []byte) bool {
	if bytes.HasPrefix([]byte(contentType), []byte("image/svg")) {
		return true
	}
	head = bytes.TrimLeft(bytes.TrimPrefix(head, []byte("\xef\xbb\xbf")), " \t\r\n")
	if len(head) > 1024 {
		head = head[:1024]
	}
	low := bytes.ToLower(head)
	return (bytes.HasPrefix(low, []byte("<?xml")) || bytes.HasPrefix(low, []byte("<svg")) || bytes.HasPrefix(low, []byte("<!--")) ||
		bytes.HasPrefix(low, []byte("<!doctype svg"))) && bytes.Contains(low, []byte("<svg"))
}

// decodeSVG draws an SVG and decodes the PNG it gives.
func decodeSVG(ctx context.Context, svg []byte) (image.Image, error) {
	if len(svg) > maxSVGBytes {
		return nil, fmt.Errorf("media: the SVG logo is over %d bytes", maxSVGBytes)
	}
	var errs []error
	for _, draw := range svgRasterisers {
		cctx, cancel := context.WithTimeout(ctx, svgRasterTimeout)
		out, err := draw(cctx, svg, svgRasterWidth)
		cancel()
		if err != nil {
			errs = append(errs, err)
			continue
		}
		img, err := png.Decode(bytes.NewReader(out))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		return img, nil
	}
	return nil, errors.Join(append([]error{errNoSVGRasteriser}, errs...)...)
}

// rsvgConvert draws with librsvg's rsvg-convert, reading the SVG on stdin. With no file name the
// SVG cannot load other local files.
func rsvgConvert(ctx context.Context, svg []byte, width int) ([]byte, error) {
	return runRaster(ctx, svg, "rsvg-convert", "--format=png", "--keep-aspect-ratio", "--width="+strconv.Itoa(width))
}

// ffmpegSVG draws with ffmpeg's SVG decoder (only in builds with librsvg).
func ffmpegSVG(ctx context.Context, svg []byte, width int) ([]byte, error) {
	return runRaster(ctx, svg, "ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "svg_pipe", "-i", "pipe:0",
		"-vf", fmt.Sprintf("scale=%d:-1", width), "-frames:v", "1", "-f", "image2pipe", "-vcodec", "png", "pipe:1")
}

func runRaster(ctx context.Context, svg []byte, name string, args ...string) ([]byte, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdin = bytes.NewReader(svg)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		msg := stderr.String()
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, fmt.Errorf("%s: %w: %s", name, err, msg)
	}
	if out.Len() == 0 {
		return nil, fmt.Errorf("%s: no image", name)
	}
	return out.Bytes(), nil
}
