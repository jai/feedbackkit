package issues

import (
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

// JudgeImages are the screenshots a judge can be shown: files that exist, of a type both judges read, small enough
// and named without a comma (Codex splits its --image list on commas), at most MaxJudgeImages. Triage goes on
// without the others.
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
		out = append(out, p)
	}
	return out
}

// judgeImageType is a screenshot's media type, by its extension.
func judgeImageType(path string) string {
	return judgeImageTypes[strings.ToLower(filepath.Ext(path))]
}
