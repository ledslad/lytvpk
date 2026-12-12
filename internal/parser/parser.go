package parser

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"l4d2-manager-next/pkg/valve/vpk"
)

// ParseVPKFile 解析VPK文件的主入口函数
// 输入文件路径,返回解析后的VPKFile结构
func ParseVPKFile(filePath string) (*VPKFile, error) {
	// 打开VPK文件
	opener := vpk.Single(filePath)
	defer opener.Close()

	archive, err := opener.ReadArchive()
	if err != nil {
		// The pinned vpk reader has no sentinel for its invalid-magic error.
		if strings.HasPrefix(err.Error(), "vpk: invalid magic: ") {
			if file, openErr := opener.Dir(); openErr == nil {
				if format := probeArchiveFormat(file); format != "" {
					return nil, &ArchiveFormatError{Format: format, cause: err}
				}
			}
		}
		return nil, err
	}

	// 创建基础文件信息
	vpkFile := &VPKFile{
		Name:          filepath.Base(filePath),
		Path:          filePath,
		PrimaryTag:    "其他", // 默认为"其他"
		SecondaryTags: make([]string, 0),
		Chapters:      make(map[string]ChapterInfo),
	}

	// 第一步:确定VPK的主要类型
	vpkType := DetermineVPKType(archive)

	parseAddonInfoFromFile(opener, findFileInArchive(archive, "addoninfo.txt"), vpkFile)

	secondaryTags := make(map[string]bool)
	chapters := make(map[string]ChapterInfo)

	// 第二步：根据类型进行专门的检测
	switch vpkType {
	case "地图":
		ProcessMapVPK(opener, archive, vpkFile, secondaryTags, chapters)
	case "人物":
		ProcessCharacterVPK(archive, vpkFile, secondaryTags)
	case "武器":
		ProcessWeaponVPK(archive, vpkFile, secondaryTags)
	default:
		// 其他类型
		vpkFile.PrimaryTag = "其他"
		vpkFile.SecondaryTags = []string{}
		vpkFile.Chapters = make(map[string]ChapterInfo)
		// 注意：不在这里 return，让它继续执行提取预览图的逻辑
	}

	// 设置最终的标签
	vpkFile.SecondaryTags = []string{}
	for tag := range secondaryTags {
		vpkFile.SecondaryTags = append(vpkFile.SecondaryTags, tag)
	}

	vpkFile.Chapters = chapters

	// 检查自定义标签并覆盖
	if pTag, sTags, _, ok := ParseFilenameTags(vpkFile.Name); ok {
		// 只有当有明确的自定义标签结构时才覆盖
		// 允许 PrimaryTag 为空字符串（如果用户删除了）?
		// 但通常 [Primary,Secondary] 格式意味着至少有一个为空?
		// 如果 [] 空的，len(tagParts)==1 ("") -> primaryTag=""
		vpkFile.PrimaryTag = pTag
		vpkFile.SecondaryTags = sTags
	}

	return vpkFile, nil
}

// ReadVPKAddonInfo reads addoninfo without extracting images or map assets.
func ReadVPKAddonInfo(filePath string) (VPKFile, error) {
	opener := vpk.Single(filePath)
	defer opener.Close()
	archive, err := opener.ReadArchive()
	if err != nil {
		return VPKFile{}, err
	}
	var info VPKFile
	parseAddonInfoFromFile(opener, findFileInArchive(archive, "addoninfo.txt"), &info)
	return info, nil
}

var tagRegex = regexp.MustCompile(`^(_)?\[(.*?)\](.*)$`)

// tagSanitizeRegex 匹配会导致文件名非法或破坏标签解析的字符：
// Windows 文件名禁止字符 (< > : " / \ | ? *) 以及标签解析相关字符 ([ ] , +)
var tagSanitizeRegex = regexp.MustCompile(`[<>:"/\\|?*\[\],+]`)

// SanitizeTag 清理标签中的特殊字符，使其能安全地写入文件名
// 将禁止字符替换为下划线并修剪两端空白
func SanitizeTag(tag string) string {
	cleaned := tagSanitizeRegex.ReplaceAllString(tag, "_")
	return strings.TrimSpace(cleaned)
}

// ParseFilenameTags 解析文件名中的标签
// 返回: primaryTag, secondaryTags, realNameWithoutTags, hasTags
func ParseFilenameTags(filename string) (string, []string, string, bool) {
	matches := tagRegex.FindStringSubmatch(filename)
	if matches == nil {
		return "", nil, filename, false
	}

	// matches[1] 是前缀 "_"
	// matches[2] 是标签内容
	// matches[3] 是剩余文件名

	// hiddenPrefix := matches[1]
	tagsContent := matches[2]
	// realName := hiddenPrefix + matches[3]

	tagParts := strings.FieldsFunc(tagsContent, func(r rune) bool {
		return r == ',' || r == '+'
	})
	var primaryTag string
	var secondaryTags []string

	if len(tagParts) > 0 {
		primaryTag = strings.TrimSpace(tagParts[0])
		for _, t := range tagParts[1:] {
			t = strings.TrimSpace(t)
			if t != "" {
				secondaryTags = append(secondaryTags, t)
			}
		}
	}

	return primaryTag, secondaryTags, matches[1] + matches[3], true
}

// GetPrimaryTags 获取所有主要标签
func GetPrimaryTags() []string {
	return []string{"地图", "人物", "武器", "其他"}
}

// GetSecondaryTags 获取指定主标签下的所有二级标签
// 从给定的VPK文件列表中提取二级标签
func GetSecondaryTags(vpkFiles []VPKFile, primaryTag string) []string {
	tagSet := make(map[string]bool)
	for _, vpkFile := range vpkFiles {
		if primaryTag == "" || vpkFile.PrimaryTag == primaryTag {
			for _, tag := range vpkFile.SecondaryTags {
				tagSet[tag] = true
			}
		}
	}

	result := make([]string, 0, len(tagSet))
	for tag := range tagSet {
		result = append(result, tag)
	}

	return result
}

// ReadVPKPreview opens one preview at a time, preferring a sibling image.
func ReadVPKPreview(filePath string, readImage func(io.Reader) string) string {
	base := strings.TrimSuffix(filePath, filepath.Ext(filePath))
	for _, ext := range []string{".jpg", ".png", ".jpeg", ".gif"} {
		file, err := os.Open(base + ext)
		if err != nil {
			continue
		}
		image := readImage(file)
		file.Close()
		if image != "" {
			return image
		}
	}

	opener := vpk.Single(filePath)
	defer opener.Close()
	archive, err := opener.ReadArchive()
	if err != nil {
		return ""
	}
	addonImage := findFileInArchive(archive, "addonimage.jpg")
	if image := readArchivePreview(opener, addonImage, readImage); image != "" {
		return image
	}
	for index := range archive.Files {
		file := &archive.Files[index]
		if file == addonImage {
			continue
		}
		switch strings.ToLower(filepath.Ext(file.Name())) {
		case ".png", ".jpg", ".jpeg":
			if image := readArchivePreview(opener, file, readImage); image != "" {
				return image
			}
		}
	}
	return ""
}

func readArchivePreview(opener *vpk.Opener, file *vpk.File, readImage func(io.Reader) string) string {
	if file == nil {
		return ""
	}
	reader, err := file.Open(opener)
	if err != nil {
		return ""
	}
	defer reader.Close()
	return readImage(reader)
}

func findFileInArchive(archive *vpk.Archive, targetName string) *vpk.File {
	for index := range archive.Files {
		file := &archive.Files[index]
		if strings.EqualFold(file.Name(), targetName) {
			return file
		}
	}
	return nil
}

// parseAddonInfoFromFile 从addoninfo.txt文件解析信息
func parseAddonInfoFromFile(opener *vpk.Opener, addonInfoFile *vpk.File, vpkFile *VPKFile) {
	// 初始化默认值
	vpkFile.Title = ""
	vpkFile.Author = ""
	vpkFile.Version = ""
	vpkFile.Desc = ""

	if addonInfoFile == nil {
		return
	}

	// 读取文件内容
	reader, err := addonInfoFile.Open(opener)
	if err != nil {
		return
	}
	defer reader.Close()

	data, err := io.ReadAll(reader)
	if err != nil {
		return
	}

	// 解析文件内容
	content := string(data)
	lines := strings.Split(content, "\n")

	// 解析每一行
	for _, line := range lines {
		line = strings.TrimSpace(line)
		// 跳过空行、注释
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}

		var key, value string

		// 检查键是否被引用 "key" "value"
		if strings.HasPrefix(line, "\"") {
			// 找到键的结束位置 (从第1个字符后开始查找第一个引号)
			keyEnd := strings.Index(line[1:], "\"")
			if keyEnd == -1 {
				continue
			}
			keyEnd++ // 调整索引，因为我们切片了

			key = line[1:keyEnd]

			// 找到值的开始位置 (必须在键之后)
			if keyEnd+1 >= len(line) {
				continue
			}
			remainder := line[keyEnd+1:]

			valStart := strings.Index(remainder, "\"")
			if valStart == -1 {
				continue
			}

			// 找到值的结束位置
			valEnd := strings.LastIndex(remainder, "\"")
			// 确保 valEnd 严格大于 valStart
			if valEnd <= valStart {
				continue
			}

			value = remainder[valStart+1 : valEnd]

		} else {
			// key "value" 模式 (遗留/宽松)
			// 确保不以 { 或 } 开头，这些是结构标记
			if strings.HasPrefix(line, "{") || strings.HasPrefix(line, "}") {
				continue
			}

			// 找到值的开始位置
			valStart := strings.Index(line, "\"")
			if valStart == -1 {
				continue
			}

			key = strings.TrimSpace(line[:valStart])

			valEnd := strings.LastIndex(line, "\"")
			if valEnd <= valStart {
				continue
			}

			value = line[valStart+1 : valEnd]
		}

		// 根据键设置对应的值
		switch strings.ToLower(key) {
		case "addontitle":
			vpkFile.Title = value
		case "addonauthor":
			vpkFile.Author = value
		case "addonversion":
			vpkFile.Version = value
		case "addondescription":
			vpkFile.Desc = value
		case "addonurl0":
			vpkFile.AddonURL0 = value
		}
	}
}
