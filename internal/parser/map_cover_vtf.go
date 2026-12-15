package parser

import (
	"encoding/binary"
	"image"
	"image/color"
)

// Valve image format identifiers used by map artwork.
const (
	mapVTFRGBA8888        = 0
	mapVTFABGR8888        = 1
	mapVTFRGB888          = 2
	mapVTFBGR888          = 3
	mapVTFARGB8888        = 11
	mapVTFBGRA8888        = 12
	mapVTFDXT1            = 13
	mapVTFDXT3            = 14
	mapVTFDXT5            = 15
	mapVTFBGRX8888        = 16
	mapVTFDXT1OneBitAlpha = 20
)

func decodeMapVTF(data []byte) image.Image {
	le := binary.LittleEndian
	if len(data) < 63 || string(data[:4]) != "VTF\x00" || le.Uint32(data[4:]) != 7 {
		return nil
	}
	minor := le.Uint32(data[8:])
	headerSize := int(le.Uint32(data[12:]))
	minimumHeader := 63
	if minor >= 2 {
		minimumHeader = 65
	}
	if minor >= 3 {
		minimumHeader = 80
	}
	if minor > 5 || headerSize < minimumHeader || headerSize > len(data) {
		return nil
	}
	width, height := int(le.Uint16(data[16:])), int(le.Uint16(data[18:]))
	const envMap = 0x4000
	if !mapCoverDimensionsOK(width, height) || le.Uint32(data[20:])&envMap != 0 ||
		le.Uint16(data[24:]) != 1 || (minor >= 2 && le.Uint16(data[63:]) != 1) {
		return nil
	}
	format := le.Uint32(data[52:])
	mipCount := int(data[56])
	if mipCount <= 0 || mipCount > 13 {
		return nil
	}
	size := mapVTFImageSize(format, width, height)
	offset := mapVTFImageOffset(data, minor, headerSize)
	if size == 0 || offset < headerSize {
		return nil
	}
	for mip := 1; mip < mipCount; mip++ {
		if width>>(mip-1) <= 1 && height>>(mip-1) <= 1 {
			return nil
		}
		offset += mapVTFImageSize(format, max(1, width>>mip), max(1, height>>mip))
	}
	if offset > len(data) || size > len(data)-offset {
		return nil
	}
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	pixels := data[offset : offset+size]
	switch format {
	case mapVTFDXT1, mapVTFDXT1OneBitAlpha, mapVTFDXT3, mapVTFDXT5:
		decodeMapDXT(img, format, pixels)
	default:
		decodeMapRGB(img, format, pixels)
	}
	return img
}

func mapVTFImageOffset(data []byte, minor uint32, headerSize int) int {
	le := binary.LittleEndian
	if minor < 3 {
		width, height := int(data[61]), int(data[62])
		if width == 0 && height == 0 {
			return headerSize
		}
		if width == 0 || height == 0 || le.Uint32(data[57:]) != mapVTFDXT1 {
			return -1
		}
		return headerSize + mapVTFImageSize(mapVTFDXT1, width, height)
	}
	count := int(le.Uint32(data[68:]))
	if count <= 0 || count > (headerSize-80)/8 {
		return -1
	}
	offset := -1
	for index := 0; index < count; index++ {
		resource := data[80+index*8 : 88+index*8]
		if resource[0] != 0x30 || resource[1] != 0 || resource[2] != 0 {
			continue
		}
		if offset != -1 || resource[3] != 0 {
			return -1
		}
		offset = int(le.Uint32(resource[4:]))
	}
	return offset
}

func mapVTFImageSize(format uint32, width, height int) int {
	switch format {
	case mapVTFDXT1, mapVTFDXT1OneBitAlpha:
		return ((width + 3) / 4) * ((height + 3) / 4) * 8
	case mapVTFDXT3, mapVTFDXT5:
		return ((width + 3) / 4) * ((height + 3) / 4) * 16
	case mapVTFRGB888, mapVTFBGR888:
		return width * height * 3
	case mapVTFRGBA8888, mapVTFABGR8888, mapVTFARGB8888, mapVTFBGRA8888, mapVTFBGRX8888:
		return width * height * 4
	default:
		return 0
	}
}

func decodeMapRGB(img *image.NRGBA, format uint32, data []byte) {
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	step := len(data) / (width * height)
	for i := 0; i < len(img.Pix); i += 4 {
		pixel := data[:step]
		var r, g, b, a byte
		a = 255
		switch format {
		case mapVTFRGB888:
			r, g, b = pixel[0], pixel[1], pixel[2]
		case mapVTFBGR888, mapVTFBGRX8888:
			b, g, r = pixel[0], pixel[1], pixel[2]
		case mapVTFRGBA8888:
			r, g, b, a = pixel[0], pixel[1], pixel[2], pixel[3]
		case mapVTFABGR8888:
			a, b, g, r = pixel[0], pixel[1], pixel[2], pixel[3]
		case mapVTFARGB8888:
			a, r, g, b = pixel[0], pixel[1], pixel[2], pixel[3]
		case mapVTFBGRA8888:
			b, g, r, a = pixel[0], pixel[1], pixel[2], pixel[3]
		}
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = r, g, b, a
		data = data[step:]
	}
}

func decodeMapDXT(img *image.NRGBA, format uint32, data []byte) {
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	blockSize := 8
	if format == mapVTFDXT3 || format == mapVTFDXT5 {
		blockSize = 16
	}
	for y := 0; y < height; y += 4 {
		for x := 0; x < width; x += 4 {
			block := data[:blockSize]
			data = data[blockSize:]
			palette := mapDXTColors(block[blockSize-8:], blockSize == 16)
			colors := binary.LittleEndian.Uint32(block[blockSize-4:])
			alpha := mapDXTAlpha(format, block)
			for row := 0; row < min(4, height-y); row++ {
				for col := 0; col < min(4, width-x); col++ {
					pixel := row*4 + col
					value := palette[(colors>>(2*pixel))&3]
					if blockSize == 16 {
						value.A = alpha[pixel]
					}
					img.SetNRGBA(x+col, y+row, value)
				}
			}
		}
	}
}

func mapDXTColors(data []byte, fourColors bool) [4]color.NRGBA {
	le := binary.LittleEndian
	first, second := le.Uint16(data), le.Uint16(data[2:])
	expand := func(value uint16) color.NRGBA {
		r, g, b := byte(value>>11), byte(value>>5)&63, byte(value)&31
		return color.NRGBA{R: r<<3 | r>>2, G: g<<2 | g>>4, B: b<<3 | b>>2, A: 255}
	}
	a, b := expand(first), expand(second)
	mix := func(left, right color.NRGBA, weight int) color.NRGBA {
		average := func(left, right byte) byte {
			return byte((int(left)*weight + int(right)) / (weight + 1))
		}
		return color.NRGBA{
			R: average(left.R, right.R),
			G: average(left.G, right.G),
			B: average(left.B, right.B),
			A: 255,
		}
	}
	if first > second || fourColors {
		return [4]color.NRGBA{a, b, mix(a, b, 2), mix(b, a, 2)}
	}
	return [4]color.NRGBA{a, b, mix(a, b, 1), {}}
}

func mapDXTAlpha(format uint32, data []byte) [16]byte {
	var alpha [16]byte
	switch format {
	case mapVTFDXT3:
		bits := binary.LittleEndian.Uint64(data)
		for i := range alpha {
			alpha[i] = byte((bits>>(4*i))&15) * 17
		}
	case mapVTFDXT5:
		var palette [8]byte
		palette[0], palette[1] = data[0], data[1]
		a, b := int(data[0]), int(data[1])
		if a > b {
			for i := 1; i <= 6; i++ {
				palette[i+1] = byte((a*(7-i) + b*i) / 7)
			}
		} else {
			for i := 1; i <= 4; i++ {
				palette[i+1] = byte((a*(5-i) + b*i) / 5)
			}
			palette[7] = 255
		}
		bits := binary.LittleEndian.Uint64(data) >> 16
		for i := range alpha {
			alpha[i] = palette[(bits>>(3*i))&7]
		}
	}
	return alpha
}
