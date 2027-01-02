package issues

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// MaxJudgeImages is how many screenshots a judge looks at; later ones are left out.
const MaxJudgeImages = 4

// maxJudgeImageBytes is the largest screenshot a judge is sent: 5 MB once base64-encoded, the Claude API's limit.
const maxJudgeImageBytes = 3_750_000

// judgeImageTypes are the picture types both judges read, by file extension.
var judgeImageTypes = map[string]string{".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".gif": "image/gif", ".webp": "image/webp"}

// JudgeImages are the screenshots a judge can be shown: files that exist, whose name and bytes are both a type both
// judges read, small enough and named without a comma (Codex splits its --image list on commas), at most
// MaxJudgeImages. Triage goes on without the others.
func JudgeImages(paths []string) []string {
	var out []string
	for _, p := range paths {
		if len(out) == MaxJudgeImages {
			break
		}
		if _, ok := judgeImageTypes[strings.ToLower(filepath.Ext(p))]; !ok || strings.Contains(p, ",") {
			continue
		}
		if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 || fi.Size() > maxJudgeImageBytes {
			continue
		}
		if head, err := readHead(p); err != nil || sniffImageType(head) == "" {
			continue
		}
		out = append(out, p)
	}
	return out
}

// sniffImageType is the media type the bytes are, when it is one both judges read; else empty. The saved name comes
// from the type the app declared, which need not match the bytes.
func sniffImageType(data []byte) string {
	t := http.DetectContentType(data[:min(512, len(data))])
	for _, known := range judgeImageTypes {
		if t == known {
			return t
		}
	}
	return ""
}

// readHead reads the first 512 bytes of a file, all that sniffing needs.
func readHead(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 512)
	n, err := f.Read(buf)
	if n == 0 {
		return nil, err
	}
	return buf[:n], nil
}
