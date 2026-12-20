package android

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
)

// decodeRawScreenshot converts the raw framebuffer emitted by `adb exec-out screencap`
// (little-endian width, height, format, colorspace header followed by RGBA pixels) into
// an RGBA image. Android versions without the colorspace field have a 12-byte header.
func decodeRawScreenshot(data []byte) (*image.RGBA, error) {
	if len(data) < 12 {
		return nil, fmt.Errorf("screenshot too small (%d bytes)", len(data))
	}
	width := int(binary.LittleEndian.Uint32(data[0:4]))
	height := int(binary.LittleEndian.Uint32(data[4:8]))
	if width <= 0 || height <= 0 || width > 8192 || height > 8192 {
		return nil, fmt.Errorf("invalid screenshot dimensions %dx%d", width, height)
	}
	pixels := width * height * 4
	if pixels <= 0 || pixels > 128*1024*1024 {
		return nil, fmt.Errorf("invalid screenshot size %dx%d", width, height)
	}
	offset := 16
	if len(data) < offset+pixels {
		offset = 12
	}
	if len(data) < offset+pixels {
		return nil, fmt.Errorf("truncated screenshot: got %d bytes, need %d", len(data), offset+pixels)
	}
	// screencap writes RGBA_8888 pixels; image.RGBA expects R,G,B,A byte order.
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	copy(img.Pix, data[offset:offset+pixels])
	return img, nil
}

func encodeJPEG(img image.Image, quality int) ([]byte, error) {
	if quality <= 0 || quality > 100 {
		quality = 80
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func encodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// decodeScreenshot inspects the bytes returned by adb exec-out screencap and
// supports both raw RGBA framebuffers and PNG output (older/newer devices).
func decodeScreenshot(data []byte) (*image.RGBA, error) {
	if len(data) >= 8 && bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		bounds := img.Bounds()
		out := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			for x := bounds.Min.X; x < bounds.Max.X; x++ {
				out.Set(x-bounds.Min.X, y-bounds.Min.Y, img.At(x, y))
			}
		}
		return out, nil
	}
	return decodeRawScreenshot(data)
}
