package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
)

const maxUploadBytes = 16 << 20

type extractResponse struct {
	Text     string `json:"text"`
	Filename string `json:"filename"`
	Chars    int    `json:"chars"`
}

func (s *server) handleExtract(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(maxUploadBytes); err != nil {
		writeError(w, http.StatusBadRequest, "文件上传请求无效")
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "没有收到文件")
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxUploadBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "读取文件失败")
		return
	}
	if len(data) > maxUploadBytes {
		writeError(w, http.StatusBadRequest, "文件不能超过 16MB")
		return
	}

	text, err := extractTextFromFile(header.Filename, data)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	text = normalizeTranscript(text)
	if text == "" {
		writeError(w, http.StatusBadRequest, "没有从文件中提取到文字")
		return
	}

	writeJSON(w, http.StatusOK, extractResponse{
		Text:     text,
		Filename: header.Filename,
		Chars:    len([]rune(text)),
	})
}

func extractTextFromFile(filename string, data []byte) (string, error) {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".txt", ".md", ".markdown":
		return decodePlainText(data), nil
	case ".vtt":
		return extractVTTText(decodePlainText(data)), nil
	case ".rtf":
		return extractRTFText(string(data)), nil
	case ".doc":
		return extractDOCText(data), nil
	case ".docx":
		return extractDOCXText(data)
	default:
		return "", errors.New("请上传 .txt、.md、.vtt、.rtf、.doc 或 .docx 文件")
	}
}

func decodePlainText(data []byte) string {
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	if len(data) >= 2 {
		if data[0] == 0xff && data[1] == 0xfe {
			return decodeUTF16(data[2:], binary.LittleEndian)
		}
		if data[0] == 0xfe && data[1] == 0xff {
			return decodeUTF16(data[2:], binary.BigEndian)
		}
	}
	return string(data)
}

func decodeUTF16(data []byte, order binary.ByteOrder) string {
	if len(data)%2 == 1 {
		data = data[:len(data)-1]
	}
	u16 := make([]uint16, 0, len(data)/2)
	for i := 0; i+1 < len(data); i += 2 {
		u16 = append(u16, order.Uint16(data[i:i+2]))
	}
	return string(utf16.Decode(u16))
}

func extractRTFText(rtf string) string {
	var out strings.Builder
	ucSkip := 1
	skipBytes := 0
	destSkipDepth := 0
	depth := 0

	for i := 0; i < len(rtf); i++ {
		ch := rtf[i]
		if skipBytes > 0 {
			skipBytes--
			continue
		}
		switch ch {
		case '{':
			depth++
		case '}':
			if destSkipDepth == depth {
				destSkipDepth = 0
			}
			if depth > 0 {
				depth--
			}
		case '\\':
			word, param, hasParam, next := readRTFControl(rtf, i+1)
			if word == "" {
				if next < len(rtf) {
					if destSkipDepth == 0 {
						switch rtf[next] {
						case '~':
							out.WriteByte(' ')
						case '-', '_':
						case '\\', '{', '}':
							out.WriteByte(rtf[next])
						}
					}
					i = next
				}
				continue
			}
			i = next - 1
			if word == "*" {
				destSkipDepth = depth
				continue
			}
			if destSkipDepth != 0 {
				continue
			}
			switch word {
			case "par", "line":
				out.WriteByte('\n')
			case "tab":
				out.WriteByte('\t')
			case "emdash":
				out.WriteString("--")
			case "endash":
				out.WriteString("-")
			case "lquote", "rquote":
				out.WriteByte('\'')
			case "ldblquote", "rdblquote":
				out.WriteByte('"')
			case "uc":
				if hasParam && param >= 0 {
					ucSkip = param
				}
			case "u":
				if hasParam {
					if param < 0 {
						param += 65536
					}
					out.WriteRune(rune(param))
					skipBytes = ucSkip
				}
			}
		case '\r', '\n':
		default:
			if destSkipDepth == 0 {
				out.WriteByte(ch)
			}
		}
	}
	return cleanExtractedText(out.String())
}

func readRTFControl(s string, start int) (string, int, bool, int) {
	if start >= len(s) {
		return "", 0, false, start
	}
	if !isASCIIAlpha(s[start]) {
		return string(s[start]), 0, false, start
	}
	i := start
	for i < len(s) && isASCIIAlpha(s[i]) {
		i++
	}
	word := s[start:i]
	sign := 1
	if i < len(s) && s[i] == '-' {
		sign = -1
		i++
	}
	paramStart := i
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	param := 0
	hasParam := i > paramStart
	if hasParam {
		param, _ = strconv.Atoi(s[paramStart:i])
		param *= sign
	}
	if i < len(s) && s[i] == ' ' {
		i++
	}
	return word, param, hasParam, i
}

func isASCIIAlpha(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
}

func extractDOCText(data []byte) string {
	texts := []string{
		extractUTF16Runs(data),
		extractASCIITextRuns(data),
	}
	return cleanExtractedText(strings.Join(texts, "\n"))
}

func extractVTTText(text string) string {
	lines := strings.Split(normalizeTranscript(text), "\n")
	var out []string
	skipBlock := false
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			skipBlock = false
			continue
		}
		upper := strings.ToUpper(line)
		if upper == "WEBVTT" || strings.HasPrefix(upper, "WEBVTT ") {
			continue
		}
		if strings.HasPrefix(upper, "NOTE") || upper == "STYLE" || upper == "REGION" {
			skipBlock = true
			continue
		}
		if skipBlock {
			continue
		}
		if strings.Contains(line, "-->") || isNumericCueID(line) {
			continue
		}
		out = append(out, stripVTTTags(line))
	}
	return cleanExtractedText(strings.Join(out, "\n"))
}

func isNumericCueID(line string) bool {
	if line == "" {
		return false
	}
	for _, r := range line {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func stripVTTTags(line string) string {
	line = regexp.MustCompile(`<[^>]+>`).ReplaceAllString(line, "")
	return strings.TrimSpace(line)
}

func extractUTF16Runs(data []byte) string {
	var out strings.Builder
	var run []uint16
	flush := func() {
		if len(run) >= 4 {
			out.WriteString(string(utf16.Decode(run)))
			out.WriteByte('\n')
		}
		run = run[:0]
	}
	for i := 0; i+1 < len(data); i += 2 {
		r := rune(binary.LittleEndian.Uint16(data[i : i+2]))
		if r == '\n' || r == '\r' || r == '\t' || (r >= 32 && r != 0xffff && unicode.IsPrint(r)) {
			run = append(run, uint16(r))
			continue
		}
		flush()
	}
	flush()
	return out.String()
}

func extractASCIITextRuns(data []byte) string {
	var out strings.Builder
	var run []byte
	flush := func() {
		if len(run) >= 8 {
			out.WriteString(string(run))
			out.WriteByte('\n')
		}
		run = run[:0]
	}
	for _, b := range data {
		if b == '\n' || b == '\r' || b == '\t' || (b >= 32 && b <= 126) {
			run = append(run, b)
			continue
		}
		flush()
	}
	flush()
	return out.String()
}

func extractDOCXText(data []byte) (string, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("读取 docx 失败: %w", err)
	}
	var out strings.Builder
	for _, file := range reader.File {
		if file.Name != "word/document.xml" {
			continue
		}
		rc, err := file.Open()
		if err != nil {
			return "", err
		}
		defer rc.Close()
		decoder := xml.NewDecoder(rc)
		for {
			token, err := decoder.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				return "", err
			}
			switch t := token.(type) {
			case xml.StartElement:
				if t.Name.Local == "tab" {
					out.WriteByte('\t')
				}
				if t.Name.Local == "br" || t.Name.Local == "p" {
					out.WriteByte('\n')
				}
			case xml.CharData:
				out.Write([]byte(t))
			}
		}
		return cleanExtractedText(out.String()), nil
	}
	return "", errors.New("docx 中没有找到正文")
}

func cleanExtractedText(text string) string {
	text = strings.ReplaceAll(text, "\x00", "")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = regexp.MustCompile(`[ \t]+`).ReplaceAllString(text, " ")
	text = regexp.MustCompile(`\n{3,}`).ReplaceAllString(text, "\n\n")
	return strings.TrimSpace(text)
}
