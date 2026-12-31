package exchange

import (
	"crypto/sha256"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"net.basov.omngo/backend/internal/config"
	"net.basov.omngo/backend/internal/storage"
)

// The first link selects the file. The digest covers the entire line.
type Arrival struct {
	Name       string `json:"name"`
	When       string `json:"when"`
	ID         string `json:"id"`
	start, end int
}

var arrivalLine = regexp.MustCompile(`^\* <span class="omn-incoming-when">([0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2})</span> · \[(?:[^\]\\]|\\.)*\]\(([^()]+)\)`)

func scanArrivals(src string) map[string]Arrival {
	rows := make(map[string]Arrival)
	offset := 0
	for line := range strings.SplitAfterSeq(src, "\n") {
		start := offset
		offset += len(line)
		m := arrivalLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		rel, err := url.PathUnescape(m[2])
		if err != nil || hrefEscapePath(rel) != m[2] {
			continue
		}
		name := ""
		if strings.HasPrefix(rel, "/") {
			for _, tree := range config.UserFileTrees {
				if strings.HasPrefix(rel, "/"+tree.Dir+"/") {
					name = "html" + rel
					break
				}
			}
		} else {
			base := strings.TrimSuffix(rel, ".html")
			if base == rel {
				base = strings.TrimSuffix(rel, ".md")
			}
			name = "md/" + incomingDirName + "/" + base + ".md"
		}
		if !storage.TrashTarget(name) {
			continue
		}
		if _, exists := rows[name]; exists {
			rows[name] = Arrival{}
			continue
		}
		rows[name] = Arrival{name, m[1], fmt.Sprintf("%x", sha256.Sum256([]byte(line))), start, offset}
	}
	return rows
}

func HasArrival(src, name string) bool {
	_, found := scanArrivals(src)[name]
	return found
}

func Arrivals(src string) map[string]Arrival {
	rows := scanArrivals(src)
	for k, row := range rows {
		if row.ID == "" {
			delete(rows, k)
		}
	}
	return rows
}

func WithoutArrival(src, name, id string) (string, bool) {
	row, ok := Arrivals(src)[name]
	if !ok || row.ID != id {
		return src, false
	}
	return src[:row.start] + src[row.end:], true
}

func (svc Service) RestoreArrival(name string, now time.Time) error {
	rel := strings.TrimSuffix(strings.TrimPrefix(name, "md/"+incomingDirName+"/"), ".md")
	label := incomingLabel(path.Base(rel), "Incoming note", "")
	return svc.addIncomingIndexLine(label, importResult{Rel: rel}.pageLink(), now)
}
