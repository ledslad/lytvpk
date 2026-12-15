package parser

import (
	"bufio"
	"bytes"
	"image"
	"path"
	"slices"
	"strings"

	"l4d2-manager-next/pkg/valve/vdf"
)

func mapCoverPath(value string) string {
	value = strings.ReplaceAll(strings.TrimSpace(value), "\\\\", "\\")
	value = strings.ToLower(strings.ReplaceAll(value, "\\", "/"))
	if value == "" || path.IsAbs(value) || strings.ContainsAny(value, ":\x00\r\n\t") {
		return ""
	}
	for component := range strings.SplitSeq(value, "/") {
		if component == "" || component == "." || component == ".." {
			return ""
		}
	}
	return value
}

func (s *mapCoverSource) missionImage(value string) image.Image {
	name := mapCoverPath(value)
	if name == "" {
		return nil
	}
	if strings.HasPrefix(name, "materials/") {
		return s.materialImage(name)
	}
	if !strings.HasPrefix(name, "vgui/") {
		if img := s.materialImage("materials/vgui/" + name); img != nil {
			return img
		}
	}
	return s.materialImage("materials/" + name)
}

func (s *mapCoverSource) materialImage(name string) image.Image {
	switch path.Ext(name) {
	case ".png", ".jpg", ".jpeg", ".vtf":
		return s.image(name)
	case ".vmt":
		name = strings.TrimSuffix(name, ".vmt")
	}
	fields := mapCoverVDFFields(s.read(name+".vmt", 16<<10), "$basetexture")
	if values := fields["$basetexture"]; len(values) == 1 {
		target := mapCoverPath(values[0])
		if target != "" {
			if !strings.HasPrefix(target, "materials/") {
				target = "materials/" + target
			}
			if img := s.image(strings.TrimSuffix(target, ".vtf") + ".vtf"); img != nil {
				return img
			}
		}
	}
	return s.image(name + ".vtf")
}

// Read top-level fields without unescaping Valve material paths such as
// vgui\requiem, where the backslash is a directory separator.
func mapCoverVDFFields(data []byte, names ...string) map[string][]string {
	if len(data) == 0 {
		return nil
	}
	reader := bufio.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	fields := make(map[string][]string)
	depth := 0
	key := ""
	for {
		word, kind, err := vdf.ReadToken(reader)
		if err != nil {
			return fields
		}
		switch kind {
		case vdf.TokenOpenBrace:
			depth++
			key = ""
		case vdf.TokenCloseBrace:
			depth--
			if depth <= 0 {
				return fields
			}
			key = ""
		case vdf.TokenString, vdf.TokenQuoted:
			if depth != 1 {
				continue
			}
			if kind == vdf.TokenQuoted {
				word = word[1 : len(word)-1]
			}
			if key == "" {
				key = strings.ToLower(word)
				continue
			}
			if slices.Contains(names, key) && len(fields[key]) < 4 {
				fields[key] = append(fields[key], word)
			}
			key = ""
		}
	}
}
