package core

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/url"
	"regexp"
	"strings"

	"github.com/mmcdole/gofeed"
)

// FeedItem is the normalized syndication item model aligned with packages/shared/contracts.ts.
type FeedItem struct {
	GUID        *string
	Title       string
	Link        *string
	Content     *string
	Summary     *string
	Author      *string
	PublishedAt *int64
}

// ParsedFeed is the normalized output of ParseFeed.
type ParsedFeed struct {
	Format  string // "rss" or "atom"
	Title   string
	SiteURL string
	Items   []FeedItem
}

// FeedInspection summarizes a parsed feed.
type FeedInspection struct {
	Format string `json:"format"`
	Title  string `json:"title"`
	Count  int    `json:"count"`
}

var doctypeRe = regexp.MustCompile(`(?i)<!DOCTYPE`)

// ParseFeed parses RSS (including RDF) or Atom XML using gofeed and maps it
// to PushRSS's standard FeedItem model, including xml:base relative URL resolution.
func ParseFeed(rawXML string, sourceURL string) (*ParsedFeed, error) {
	if strings.TrimSpace(rawXML) == "" || doctypeRe.MatchString(rawXML) {
		return nil, errors.New("Feed XML 格式无效")
	}

	// Single-pass XML structural scan: verifies well-formedness, rejects non-feed roots,
	// and captures xml:base attributes that gofeed does not propagate.
	meta, err := scanXMLBases(rawXML, sourceURL)
	if err != nil {
		return nil, errors.New("Feed XML 格式无效")
	}

	parser := gofeed.NewParser()
	parser.RSSTranslator = &gofeed.DefaultRSSTranslator{DisableContentImageScan: true}
	parsed, err := parser.ParseString(rawXML)
	if err != nil {
		return nil, errors.New("Feed XML 格式无效")
	}
	if parsed.FeedType != "rss" && parsed.FeedType != "atom" {
		return nil, errors.New("仅支持 RSS 与 Atom")
	}
	if parsed.FeedType == "rss" && !meta.hasChannel {
		return nil, errors.New("Feed XML 格式无效")
	}

	siteURL := ""
	if parsed.Link != "" {
		base := cmp.Or(meta.feedLinkBase, meta.feedBase)
		if resolved := resolveHTTPURL(parsed.Link, base); resolved != nil {
			siteURL = *resolved
		}
	}

	items := make([]FeedItem, 0, len(parsed.Items))
	for i, item := range parsed.Items {
		itemBase := meta.feedBase
		if i < len(meta.itemBases) && meta.itemBases[i] != "" {
			itemBase = meta.itemBases[i]
		}
		linkBase := itemBase
		if i < len(meta.itemLinkBases) && meta.itemLinkBases[i] != "" {
			linkBase = meta.itemLinkBases[i]
		}

		title := strings.TrimSpace(item.Title)
		if parsed.FeedType == "atom" && i < len(meta.itemHTMLTitles) && meta.itemHTMLTitles[i] {
			title = decodeXMLEntities(title)
		}
		title = cmp.Or(title, "无标题")

		rawGUID := strings.TrimSpace(item.GUID)
		if parsed.FeedType == "atom" && i < len(meta.itemRawIDs) && meta.itemRawIDs[i] != "" {
			rawGUID = meta.itemRawIDs[i]
		}
		var guid *string
		if rawGUID != "" {
			guid = &rawGUID
		}

		link := resolveHTTPURL(item.Link, linkBase)

		var content *string
		if c := strings.TrimSpace(item.Content); c != "" {
			content = &c
		}

		var summary *string
		if s := strings.TrimSpace(item.Description); s != "" {
			summary = &s
		}

		author := formatAuthors(item.Authors, item.Author)

		var publishedAt *int64
		if item.PublishedParsed != nil {
			publishedAt = new(item.PublishedParsed.UTC().UnixMilli())
		} else if parsed.FeedType == "atom" && item.UpdatedParsed != nil {
			publishedAt = new(item.UpdatedParsed.UTC().UnixMilli())
		}

		items = append(items, FeedItem{
			GUID:        guid,
			Title:       title,
			Link:        link,
			Content:     content,
			Summary:     summary,
			Author:      author,
			PublishedAt: publishedAt,
		})
	}

	return &ParsedFeed{
		Format:  parsed.FeedType,
		Title:   strings.TrimSpace(parsed.Title),
		SiteURL: siteURL,
		Items:   items,
	}, nil
}

// InspectFeed parses rawXML and returns format, title, and item count.
func InspectFeed(rawXML string) (FeedInspection, error) {
	parsed, err := ParseFeed(rawXML, "")
	if err != nil {
		return FeedInspection{}, err
	}
	return FeedInspection{
		Format: parsed.Format,
		Title:  parsed.Title,
		Count:  len(parsed.Items),
	}, nil
}

// Fingerprint computes a feed-scoped deduplication fingerprint matching
// packages/core/feed.ts:
//  1. "guid:<guid>"
//  2. "link:<link>"
//  3. "hash:<sha256(JSON.stringify([title, publishedAt]))>"
func Fingerprint(item FeedItem) string {
	if item.GUID != nil && *item.GUID != "" {
		return "guid:" + *item.GUID
	}
	if item.Link != nil && *item.Link != "" {
		return "link:" + *item.Link
	}
	var pub any
	if item.PublishedAt != nil {
		pub = *item.PublishedAt
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode([]any{item.Title, pub})
	payload := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	sum := sha256.Sum256(payload)
	return "hash:" + hex.EncodeToString(sum[:])
}

func formatAuthors(authors []*gofeed.Person, primary *gofeed.Person) *string {
	list := authors
	if len(list) == 0 && primary != nil {
		list = []*gofeed.Person{primary}
	}
	if len(list) == 0 {
		return nil
	}
	names := make([]string, 0, len(list))
	for _, a := range list {
		if a == nil {
			continue
		}
		if name := strings.TrimSpace(a.Name); name != "" {
			names = append(names, name)
		} else if email := strings.TrimSpace(a.Email); email != "" {
			names = append(names, email)
		}
	}
	if len(names) == 0 {
		return nil
	}
	return new(strings.Join(names, ", "))
}

func resolveHTTPURL(raw string, base string) *string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	ref, err := url.Parse(trimmed)
	if err != nil {
		return nil
	}
	var resolved *url.URL
	if ref.IsAbs() {
		resolved = ref
	} else if base != "" {
		baseURL, err := url.Parse(base)
		if err != nil {
			return nil
		}
		resolved = baseURL.ResolveReference(ref)
	} else {
		return nil
	}
	scheme := strings.ToLower(resolved.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil
	}
	resolved.Scheme = scheme
	return new(resolved.String())
}

type xmlBaseMeta struct {
	hasChannel     bool
	feedBase       string
	feedLinkBase   string
	itemBases      []string
	itemLinkBases  []string
	itemRawIDs     []string
	itemHTMLTitles []bool
}

func scanXMLBases(rawXML string, sourceURL string) (xmlBaseMeta, error) {
	dec := xml.NewDecoder(strings.NewReader(rawXML))
	dec.Strict = true

	var (
		meta           xmlBaseMeta
		rootSeen       bool
		isAtom         bool
		baseStack      = []string{sourceURL}
		inItem         bool
		currentItemIdx = -1
		feedLinkSet    bool
		itemLinkSet    bool
		inAtomID       bool
		atomIDDepth    int
		atomIDBuf      strings.Builder
		depth          = 0
		itemDepth      = 0
		channelDepth   = 0
	)

	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return xmlBaseMeta{}, err
		}

		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			local := strings.ToLower(t.Name.Local)
			currentBase := baseStack[len(baseStack)-1]
			if xb := findXMLBase(t.Attr); xb != "" {
				if resolved := resolveHTTPURL(xb, currentBase); resolved != nil {
					currentBase = *resolved
				}
			}
			baseStack = append(baseStack, currentBase)

			if !rootSeen {
				rootSeen = true
				switch local {
				case "feed":
					isAtom = true
					meta.feedBase = currentBase
				case "rss", "rdf":
					meta.feedBase = currentBase
				default:
					return xmlBaseMeta{}, errors.New("unsupported root element")
				}
				continue
			}

			if !isAtom && local == "channel" && channelDepth == 0 {
				meta.hasChannel = true
				meta.feedBase = currentBase
				channelDepth = depth
				continue
			}

			if (isAtom && local == "entry" && !inItem) || (!isAtom && local == "item" && !inItem) {
				inItem = true
				itemDepth = depth
				itemLinkSet = false
				meta.itemBases = append(meta.itemBases, currentBase)
				meta.itemLinkBases = append(meta.itemLinkBases, currentBase)
				meta.itemRawIDs = append(meta.itemRawIDs, "")
				meta.itemHTMLTitles = append(meta.itemHTMLTitles, false)
				currentItemIdx = len(meta.itemBases) - 1
				continue
			}

			if isAtom && inItem && depth == itemDepth+1 {
				switch local {
				case "id":
					if meta.itemRawIDs[currentItemIdx] == "" {
						inAtomID = true
						atomIDDepth = depth
						atomIDBuf.Reset()
					}
				case "title":
					if isHTMLTypeAttr(t.Attr) {
						meta.itemHTMLTitles[currentItemIdx] = true
					}
				}
			}

			if local == "link" {
				if inItem && depth == itemDepth+1 && !itemLinkSet {
					if !isAtom || isAlternateRel(t.Attr) {
						meta.itemLinkBases[currentItemIdx] = currentBase
						itemLinkSet = true
					}
				} else if !inItem && !feedLinkSet {
					if (isAtom && depth == 2 && isAlternateRel(t.Attr)) || (!isAtom && channelDepth > 0 && depth == channelDepth+1) {
						meta.feedLinkBase = currentBase
						feedLinkSet = true
					}
				}
			}

		case xml.CharData:
			if inAtomID {
				atomIDBuf.Write(t)
			}

		case xml.EndElement:
			if inAtomID && depth == atomIDDepth {
				inAtomID = false
				if currentItemIdx >= 0 {
					meta.itemRawIDs[currentItemIdx] = strings.TrimSpace(atomIDBuf.String())
				}
			}
			if inItem && depth == itemDepth {
				inItem = false
				itemDepth = 0
				currentItemIdx = -1
			}
			if channelDepth > 0 && depth == channelDepth {
				channelDepth = 0
			}
			if len(baseStack) > 1 {
				baseStack = baseStack[:len(baseStack)-1]
			}
			depth--
		}
	}

	if !rootSeen || depth != 0 {
		return xmlBaseMeta{}, errors.New("incomplete XML document")
	}
	return meta, nil
}

func isHTMLTypeAttr(attrs []xml.Attr) bool {
	for _, a := range attrs {
		if strings.EqualFold(a.Name.Local, "type") && a.Name.Space == "" {
			v := strings.TrimSpace(strings.ToLower(a.Value))
			return v == "html" || v == "text/html"
		}
	}
	return false
}

var xmlEntityRe = regexp.MustCompile(`(?i)&(#x[\da-f]+|#\d+|amp|lt|gt|apos|quot);`)

func decodeXMLEntities(s string) string {
	return xmlEntityRe.ReplaceAllStringFunc(s, func(entity string) string {
		ref := entity[1 : len(entity)-1]
		switch strings.ToLower(ref) {
		case "amp":
			return "&"
		case "lt":
			return "<"
		case "gt":
			return ">"
		case "apos":
			return "'"
		case "quot":
			return `"`
		}
		if digits, ok := strings.CutPrefix(ref, "#"); ok {
			base := 10
			if after, ok := strings.CutPrefix(digits, "x"); ok {
				base = 16
				digits = after
			} else if after, ok := strings.CutPrefix(digits, "X"); ok {
				base = 16
				digits = after
			}
			var cp uint64
			for i := range len(digits) {
				ch := digits[i]
				var d uint64
				switch {
				case ch >= '0' && ch <= '9':
					d = uint64(ch - '0')
				case base == 16 && ch >= 'a' && ch <= 'f':
					d = uint64(ch-'a') + 10
				case base == 16 && ch >= 'A' && ch <= 'F':
					d = uint64(ch-'A') + 10
				default:
					return entity
				}
				cp = cp*uint64(base) + d
				if cp > 0x10ffff {
					return entity
				}
			}
			return string(rune(cp))
		}
		return entity
	})
}

func findXMLBase(attrs []xml.Attr) string {
	for _, a := range attrs {
		if strings.EqualFold(a.Name.Local, "base") &&
			(a.Name.Space == "xml" || a.Name.Space == "http://www.w3.org/XML/1998/namespace") {
			return strings.TrimSpace(a.Value)
		}
	}
	return ""
}

func isAlternateRel(attrs []xml.Attr) bool {
	for _, a := range attrs {
		if strings.EqualFold(a.Name.Local, "rel") && a.Name.Space == "" {
			rel := strings.TrimSpace(strings.ToLower(a.Value))
			return rel == "" || rel == "alternate"
		}
	}
	return true
}
