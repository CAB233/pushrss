package core

import (
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// OpmlFeedInput is the input model for ExportOPML.
type OpmlFeedInput struct {
	URL      string
	Title    string
	Category string
	SiteURL  string
}

// OpmlEntry is a parsed feed entry from ParseOPML.
type OpmlEntry struct {
	URL      string
	Title    string
	Category string
}

// ExportOPML generates a standard OPML 2.0 XML document grouped by category.
func ExportOPML(feeds []OpmlFeedInput, createdAt time.Time) string {
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	categoryOrder := make([]string, 0)
	grouped := make(map[string][]OpmlFeedInput)
	for _, feed := range feeds {
		cat := strings.TrimSpace(feed.Category)
		if cat == "" {
			cat = "未分类"
		}
		if _, exists := grouped[cat]; !exists {
			categoryOrder = append(categoryOrder, cat)
		}
		grouped[cat] = append(grouped[cat], feed)
	}

	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	b.WriteString("<opml version=\"2.0\">\n")
	b.WriteString("  <head>\n")
	b.WriteString("    <title>PushRSS 订阅源</title>\n")
	b.WriteString("    <dateCreated>")
	b.WriteString(escapeXMLAttr(createdAt.UTC().Format(http.TimeFormat)))
	b.WriteString("</dateCreated>\n")
	b.WriteString("  </head>\n")
	b.WriteString("  <body>\n")

	for _, cat := range categoryOrder {
		escCat := escapeXMLAttr(cat)
		b.WriteString("    <outline text=\"")
		b.WriteString(escCat)
		b.WriteString("\" title=\"")
		b.WriteString(escCat)
		b.WriteString("\">\n")
		for _, feed := range grouped[cat] {
			label := strings.TrimSpace(feed.Title)
			if label == "" {
				label = feed.URL
			}
			escLabel := escapeXMLAttr(label)
			escURL := escapeXMLAttr(feed.URL)
			b.WriteString("      <outline type=\"rss\" text=\"")
			b.WriteString(escLabel)
			b.WriteString("\" title=\"")
			b.WriteString(escLabel)
			b.WriteString("\" xmlUrl=\"")
			b.WriteString(escURL)
			b.WriteString("\"")
			if site := strings.TrimSpace(feed.SiteURL); site != "" {
				b.WriteString(" htmlUrl=\"")
				b.WriteString(escapeXMLAttr(site))
				b.WriteString("\"")
			}
			b.WriteString(" />\n")
		}
		b.WriteString("    </outline>\n")
	}

	b.WriteString("  </body>\n")
	b.WriteString("</opml>\n")
	return b.String()
}

// ParseOPML parses feed entries and their parent folder categories from an OPML document.
func ParseOPML(rawXML string) ([]OpmlEntry, error) {
	dec := xml.NewDecoder(strings.NewReader(rawXML))
	dec.Strict = false
	dec.AutoClose = xml.HTMLAutoClose
	dec.Entity = xml.HTMLEntity

	var (
		hasOPML bool
		entries = make([]OpmlEntry, 0)
		stack   = make([]string, 0)
	)

	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, errors.New("OPML 格式无效")
		}

		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			if name == "opml" {
				hasOPML = true
				continue
			}
			if name != "outline" {
				continue
			}
			attrs := make(map[string]string, len(t.Attr))
			for _, a := range t.Attr {
				attrs[strings.ToLower(a.Name.Local)] = strings.TrimSpace(a.Value)
			}
			xmlURL := attrs["xmlurl"]
			if xmlURL != "" {
				category := "未分类"
				for i := len(stack) - 1; i >= 0; i-- {
					if stack[i] != "" {
						category = stack[i]
						break
					}
				}
				title := attrs["title"]
				if title == "" {
					title = attrs["text"]
				}
				entries = append(entries, OpmlEntry{
					URL:      xmlURL,
					Title:    title,
					Category: category,
				})
				stack = append(stack, "")
			} else {
				folder := attrs["text"]
				if folder == "" {
					folder = attrs["title"]
				}
				stack = append(stack, folder)
			}
		case xml.EndElement:
			if strings.EqualFold(t.Name.Local, "outline") && len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}

	if !hasOPML {
		return nil, errors.New("OPML 格式无效")
	}
	return entries, nil
}

func escapeXMLAttr(value string) string {
	var b strings.Builder
	b.Grow(len(value))
	for _, r := range value {
		if r < 0x20 && r != 0x09 && r != 0x0a && r != 0x0d {
			continue
		}
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&apos;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
