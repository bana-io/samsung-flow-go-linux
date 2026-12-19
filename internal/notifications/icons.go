package notifications

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
)

// ResolveOrSaveIcon saves a Base64 PNG/JPEG image as noti_<hashCode>_<ticks>.png inside imagesDir,
// or reuses an already-cached file matching hashCode when b64Data is empty, matching ImageNotificationParsingElement.
func ResolveOrSaveIcon(imagesDir, b64Data string, hashCode int32, ticks int64) string {
	if hashCode == 0 && strings.TrimSpace(b64Data) == "" {
		return ""
	}
	_ = os.MkdirAll(imagesDir, 0o700)
	targetName := fmt.Sprintf("noti_%d_%d.png", hashCode, ticks)
	targetPath := filepath.Join(imagesDir, targetName)

	if trimmed := strings.TrimSpace(b64Data); trimmed != "" {
		cleaned := strings.Map(func(r rune) rune {
			if r == '\r' || r == '\n' || r == ' ' || r == '\t' {
				return -1
			}
			return r
		}, trimmed)
		raw, err := base64.StdEncoding.DecodeString(cleaned)
		if err != nil || len(raw) == 0 {
			return ""
		}
		if err := os.WriteFile(targetPath, raw, 0o600); err != nil {
			return ""
		}
		return targetPath
	}

	// Empty base64 with non-zero hashCode -> reuse existing cached icon matching hashCode!
	prefix := fmt.Sprintf("noti_%d_", hashCode)
	entries, err := os.ReadDir(imagesDir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, prefix) && !strings.HasSuffix(name, "_c.png") && !strings.HasSuffix(name, "_m.png") {
			return filepath.Join(imagesDir, name)
		}
	}
	return ""
}

// ComposeSmallIconOnCircle composites smallIconPath centered onto a solid circle of argbColor,
// matching ImageUtility.CombineIconInCenterOfCircle (*_c.png).
func ComposeSmallIconOnCircle(smallIconPath string, argbColor int32) string {
	if smallIconPath == "" {
		return ""
	}
	outPath := strings.TrimSuffix(smallIconPath, filepath.Ext(smallIconPath)) + "_c.png"
	if _, err := os.Stat(outPath); err == nil {
		return outPath
	}
	raw, err := os.ReadFile(smallIconPath)
	if err != nil {
		return smallIconPath
	}
	srcImg, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return smallIconPath
	}

	const size = 64
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	u := uint32(argbColor)
	a := uint8(u >> 24)
	if a == 0 {
		a = 0xFF
	}
	bg := color.RGBA{
		R: uint8((u >> 16) & 0xFF),
		G: uint8((u >> 8) & 0xFF),
		B: uint8(u & 0xFF),
		A: a,
	}
	if bg.R == 0 && bg.G == 0 && bg.B == 0 {
		bg = color.RGBA{R: 0x38, G: 0x7A, B: 0xFF, A: 0xFF}
	}

	center := float64(size) / 2.0
	radSq := center * center
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx := float64(x) + 0.5 - center
			dy := float64(y) + 0.5 - center
			if dx*dx+dy*dy <= radSq {
				dst.SetRGBA(x, y, bg)
			}
		}
	}

	sb := srcImg.Bounds()
	iconW, iconH := sb.Dx(), sb.Dy()
	if iconW > 0 && iconH > 0 {
		targetIconSz := size / 2
		ox := (size - targetIconSz) / 2
		oy := (size - targetIconSz) / 2
		for y := 0; y < targetIconSz; y++ {
			sy := sb.Min.Y + (y*iconH)/targetIconSz
			for x := 0; x < targetIconSz; x++ {
				sx := sb.Min.X + (x*iconW)/targetIconSz
				draw.Draw(dst, image.Rect(ox+x, oy+y, ox+x+1, oy+y+1), srcImg, image.Point{X: sx, Y: sy}, draw.Over)
			}
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return smallIconPath
	}
	if err := os.WriteFile(outPath, buf.Bytes(), 0o600); err != nil {
		return smallIconPath
	}
	return outPath
}
