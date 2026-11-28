package app

import (
	"bytes"
	"encoding/base64"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"

	"golang.org/x/image/draw"
	"vpk-manager/internal/parser"
)

// GetVPKListThumbnail returns a small static image for the MOD list.
func (a *App) GetVPKListThumbnail(filePath string) string {
	if _, ok := a.vpkCache.Load(filePath); !ok {
		return ""
	}
	return parser.ReadVPKPreview(filePath, makeVPKListThumbnail)
}

// GetVPKPreviewImage reads the original for an explicitly opened preview.
func (a *App) GetVPKPreviewImage(filePath string) string {
	if _, ok := a.vpkCache.Load(filePath); !ok {
		return ""
	}
	return parser.ReadVPKPreview(filePath, func(reader io.Reader) string {
		data, err := io.ReadAll(reader)
		if err != nil {
			return ""
		}
		_, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return ""
		}
		return "data:image/" + format + ";base64," + base64.StdEncoding.EncodeToString(data)
	})
}

func makeVPKListThumbnail(reader io.Reader) string {
	source, _, err := image.Decode(reader)
	if err != nil {
		return ""
	}

	bounds := source.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width == 0 || height == 0 {
		return ""
	}
	const maxWidth, maxHeight = 160, 120
	if width > maxWidth {
		height = max(1, height*maxWidth/width)
		width = maxWidth
	}
	if height > maxHeight {
		width = max(1, width*maxHeight/height)
		height = maxHeight
	}
	thumbnail := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.ApproxBiLinear.Scale(thumbnail, thumbnail.Bounds(), source, bounds, draw.Src, nil)

	var buffer bytes.Buffer
	format := "jpeg"
	if thumbnail.Opaque() {
		err = jpeg.Encode(&buffer, thumbnail, &jpeg.Options{Quality: 80})
	} else {
		format = "png"
		err = png.Encode(&buffer, thumbnail)
	}
	if err != nil {
		return ""
	}
	return "data:image/" + format + ";base64," + base64.StdEncoding.EncodeToString(buffer.Bytes())
}
