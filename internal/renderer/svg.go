package renderer

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// MaxSVGBytes caps raw fenced SVG payloads to keep Git commits, snapshots, and HTML small.
const (
	MaxSVGBytes        = 128 * 1024
	maxSVGNestingDepth = 32
	maxSVGUseElements  = 128
)

// SVGFigure holds a sanitized fenced SVG figure along with extracted accessibility metadata
// and any non-fatal sanitization diagnostics.
type SVGFigure struct {
	RawSVG       string
	SanitizedSVG string
	Title        string
	Description  string
	AltText      string
	HasViewBox   bool
	Stripped     []string
}

var (
	svgSafeFragmentRefRe = regexp.MustCompile(`^#[A-Za-z][A-Za-z0-9_.:-]*$`)
	svgURLFuncRe         = regexp.MustCompile(`(?i)url\s*\(([^)]*)\)`)
	svgDangerousValueRe  = regexp.MustCompile(`(?i)(?:javascript\s*:|vbscript\s*:|data\s*:|expression\s*\(|@import|behavior\s*:|-moz-binding)`)
	svgSafeStylePropRe   = regexp.MustCompile(`^[a-zA-Z-]+$`)
)

// allowedSVGElements is a strict allowlist of static, presentation-only SVG elements.
// Scripting, animation, links, foreignObject, embedded raster images, and stylesheets are excluded.
var allowedSVGElements = map[string]bool{
	"svg":            true,
	"g":              true,
	"defs":           true,
	"symbol":         true,
	"use":            true,
	"title":          true,
	"desc":           true,
	"clippath":       true,
	"mask":           true,
	"pattern":        true,
	"marker":         true,
	"rect":           true,
	"circle":         true,
	"ellipse":        true,
	"line":           true,
	"polyline":       true,
	"polygon":        true,
	"path":           true,
	"text":           true,
	"tspan":          true,
	"textpath":       true,
	"lineargradient": true,
	"radialgradient": true,
	"stop":           true,
}

// allowedSVGAttrs is a strict allowlist of static geometric, presentation, and accessibility attributes.
var allowedSVGAttrs = map[string]bool{
	"id":                  true,
	"class":               true,
	"role":                true,
	"aria-label":          true,
	"aria-labelledby":     true,
	"aria-describedby":    true,
	"aria-hidden":         true,
	"viewbox":             true,
	"preserveaspectratio": true,
	"width":               true,
	"height":              true,
	"x":                   true,
	"y":                   true,
	"x1":                  true,
	"y1":                  true,
	"x2":                  true,
	"y2":                  true,
	"cx":                  true,
	"cy":                  true,
	"r":                   true,
	"rx":                  true,
	"ry":                  true,
	"fx":                  true,
	"fy":                  true,
	"fr":                  true,
	"dx":                  true,
	"dy":                  true,
	"d":                   true,
	"points":              true,
	"pathlength":          true,
	"transform":           true,
	"fill":                true,
	"fill-opacity":        true,
	"fill-rule":           true,
	"stroke":              true,
	"stroke-width":        true,
	"stroke-opacity":      true,
	"stroke-linecap":      true,
	"stroke-linejoin":     true,
	"stroke-miterlimit":   true,
	"stroke-dasharray":    true,
	"stroke-dashoffset":   true,
	"opacity":             true,
	"color":               true,
	"font-family":         true,
	"font-size":           true,
	"font-weight":         true,
	"font-style":          true,
	"font-variant":        true,
	"letter-spacing":      true,
	"word-spacing":        true,
	"text-anchor":         true,
	"text-decoration":     true,
	"dominant-baseline":   true,
	"alignment-baseline":  true,
	"baseline-shift":      true,
	"writing-mode":        true,
	"direction":           true,
	"clip-path":           true,
	"clip-rule":           true,
	"mask":                true,
	"marker-start":        true,
	"marker-mid":          true,
	"marker-end":          true,
	"markerwidth":         true,
	"markerheight":        true,
	"markerunits":         true,
	"refx":                true,
	"refy":                true,
	"orient":              true,
	"offset":              true,
	"stop-color":          true,
	"stop-opacity":        true,
	"gradientunits":       true,
	"gradienttransform":   true,
	"spreadmethod":        true,
	"patternunits":        true,
	"patterncontentunits": true,
	"patterntransform":    true,
	"clippathunits":       true,
	"maskunits":           true,
	"maskcontentunits":    true,
	"startoffset":         true,
	"method":              true,
	"spacing":             true,
	"vector-effect":       true,
	"shape-rendering":     true,
	"text-rendering":      true,
	"paint-order":         true,
	"visibility":          true,
	"display":             true,
	"overflow":            true,
	"style":               true,
	"href":                true,
	"lang":                true,
	"space":               true,
}

var allowedSVGStyleProps = map[string]bool{
	"fill":              true,
	"fill-opacity":      true,
	"fill-rule":         true,
	"stroke":            true,
	"stroke-width":      true,
	"stroke-opacity":    true,
	"stroke-linecap":    true,
	"stroke-linejoin":   true,
	"stroke-dasharray":  true,
	"stroke-dashoffset": true,
	"opacity":           true,
	"color":             true,
	"font-family":       true,
	"font-size":         true,
	"font-weight":       true,
	"font-style":        true,
	"letter-spacing":    true,
	"text-anchor":       true,
	"text-decoration":   true,
	"dominant-baseline": true,
	"visibility":        true,
	"display":           true,
	"paint-order":       true,
	"vector-effect":     true,
}

func hasUnsafeCSSSyntax(val string) bool {
	// Reject CSS backslash escapes (e.g. u\72 l(...)), CSS comments (url/**/(...)), and control bytes.
	if strings.Contains(val, `\`) || strings.Contains(val, "/*") || strings.Contains(val, "*/") {
		return true
	}
	for i := 0; i < len(val); i++ {
		c := val[i]
		if c < 0x20 && c != '\t' && c != '\n' && c != '\r' {
			return true
		}
	}
	return false
}

func isSafeSVGURLReferences(val string) bool {
	if hasUnsafeCSSSyntax(val) || svgDangerousValueRe.MatchString(val) {
		return false
	}
	matches := svgURLFuncRe.FindAllStringSubmatch(val, -1)
	for _, m := range matches {
		if len(m) < 2 {
			return false
		}
		target := strings.TrimSpace(m[1])
		target = strings.Trim(target, `"'`)
		target = strings.TrimSpace(target)
		if !svgSafeFragmentRefRe.MatchString(target) {
			return false
		}
	}
	return true
}

func sanitizeSVGStyleAttr(raw string) (string, bool) {
	if strings.TrimSpace(raw) == "" {
		return "", false
	}
	if hasUnsafeCSSSyntax(raw) {
		return "", true
	}
	var kept []string
	strippedAny := false
	for _, decl := range strings.Split(raw, ";") {
		decl = strings.TrimSpace(decl)
		if decl == "" {
			continue
		}
		colon := strings.IndexByte(decl, ':')
		if colon <= 0 {
			strippedAny = true
			continue
		}
		prop := strings.ToLower(strings.TrimSpace(decl[:colon]))
		val := strings.TrimSpace(decl[colon+1:])
		if !svgSafeStylePropRe.MatchString(prop) || !allowedSVGStyleProps[prop] || val == "" {
			strippedAny = true
			continue
		}
		if hasUnsafeCSSSyntax(val) || svgDangerousValueRe.MatchString(val) || !isSafeSVGURLReferences(val) {
			strippedAny = true
			continue
		}
		kept = append(kept, prop+": "+val)
	}
	return strings.Join(kept, "; "), strippedAny
}

func canonicalSVGElementName(lower string) string {
	switch lower {
	case "clippath":
		return "clipPath"
	case "textpath":
		return "textPath"
	case "lineargradient":
		return "linearGradient"
	case "radialgradient":
		return "radialGradient"
	default:
		return lower
	}
}

func canonicalSVGAttrName(lower string) string {
	switch lower {
	case "viewbox":
		return "viewBox"
	case "preserveaspectratio":
		return "preserveAspectRatio"
	case "pathlength":
		return "pathLength"
	case "markerwidth":
		return "markerWidth"
	case "markerheight":
		return "markerHeight"
	case "markerunits":
		return "markerUnits"
	case "refx":
		return "refX"
	case "refy":
		return "refY"
	case "gradientunits":
		return "gradientUnits"
	case "gradienttransform":
		return "gradientTransform"
	case "spreadmethod":
		return "spreadMethod"
	case "patternunits":
		return "patternUnits"
	case "patterncontentunits":
		return "patternContentUnits"
	case "patterntransform":
		return "patternTransform"
	case "clippathunits":
		return "clipPathUnits"
	case "maskunits":
		return "maskUnits"
	case "maskcontentunits":
		return "maskContentUnits"
	case "startoffset":
		return "startOffset"
	default:
		return lower
	}
}

func appendUniqueReason(dst []string, reason string) []string {
	for _, existing := range dst {
		if existing == reason {
			return dst
		}
	}
	return append(dst, reason)
}

// SanitizeSVG validates and re-serializes an inline SVG document using a strict element
// and attribute allowlist. It rejects malformed XML, DOCTYPE/entity directives, non-SVG roots,
// and payloads larger than MaxSVGBytes, and strips scripting, foreignObject, and external URLs.
func SanitizeSVG(raw string) (*SVGFigure, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("empty SVG block")
	}
	if len(trimmed) > MaxSVGBytes {
		return nil, fmt.Errorf("SVG exceeds maximum size of %d bytes (%d bytes)", MaxSVGBytes, len(trimmed))
	}

	dec := xml.NewDecoder(strings.NewReader(trimmed))
	dec.Strict = true

	var out bytes.Buffer
	enc := xml.NewEncoder(&out)

	var (
		seenRoot         bool
		rootClosed       bool
		skipDepth        int
		openDepth        int
		useCount         int
		inTitle          bool
		inDesc           bool
		titleBuf         strings.Builder
		descBuf          strings.Builder
		rootAria         string
		hasViewBox       bool
		stripped         []string
		openTagName      []string
		openTagIDs       []string
		idsContainingUse = make(map[string]bool)
		useTargets       []string
	)

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("invalid SVG XML: %w", err)
		}

		switch t := tok.(type) {
		case xml.Directive:
			return nil, errors.New("XML DOCTYPE and entity directives are forbidden in SVG")

		case xml.ProcInst:
			if strings.EqualFold(t.Target, "xml") {
				continue
			}
			stripped = appendUniqueReason(stripped, "processing-instruction:<?"+t.Target+"?>")
			continue

		case xml.Comment:
			// Strip comments cleanly during re-serialization.
			continue

		case xml.StartElement:
			if skipDepth > 0 {
				skipDepth++
				continue
			}
			localLower := strings.ToLower(strings.TrimSpace(t.Name.Local))
			if !seenRoot {
				if localLower != "svg" {
					return nil, fmt.Errorf("root element must be <svg>, got <%s>", t.Name.Local)
				}
				seenRoot = true
			} else if rootClosed {
				return nil, errors.New("unexpected content after closing </svg>")
			}

			if !allowedSVGElements[localLower] {
				stripped = appendUniqueReason(stripped, "element:<"+t.Name.Local+">")
				skipDepth = 1
				continue
			}
			if openDepth >= maxSVGNestingDepth {
				return nil, fmt.Errorf("SVG element nesting exceeds maximum depth of %d", maxSVGNestingDepth)
			}
			if localLower == "use" {
				useCount++
				if useCount > maxSVGUseElements {
					return nil, fmt.Errorf("SVG contains too many <use> elements (max %d)", maxSVGUseElements)
				}
				for _, ancestorID := range openTagIDs {
					if ancestorID != "" {
						idsContainingUse[ancestorID] = true
					}
				}
			}

			canonName := canonicalSVGElementName(localLower)
			cleanAttrs := make([]xml.Attr, 0, len(t.Attr)+1)
			seenAttrs := make(map[string]bool, len(t.Attr)+1)
			var currentElemID string

			if openDepth == 0 {
				cleanAttrs = append(cleanAttrs, xml.Attr{
					Name:  xml.Name{Local: "xmlns"},
					Value: "http://www.w3.org/2000/svg",
				})
				seenAttrs["xmlns"] = true
			}

			for _, attr := range t.Attr {
				attrLocal := strings.ToLower(strings.TrimSpace(attr.Name.Local))
				attrSpace := strings.ToLower(strings.TrimSpace(attr.Name.Space))
				if attrLocal == "" {
					continue
				}
				// Drop namespace declarations; we emit canonical xmlns on root <svg>.
				if attrLocal == "xmlns" || attrSpace == "xmlns" {
					continue
				}
				// Always drop event handlers (onload, onclick, onerror, etc.).
				if strings.HasPrefix(attrLocal, "on") {
					stripped = appendUniqueReason(stripped, "attribute:"+attr.Name.Local)
					continue
				}
				if !allowedSVGAttrs[attrLocal] {
					stripped = appendUniqueReason(stripped, "attribute:"+attr.Name.Local)
					continue
				}

				// Normalize xlink:href -> href (SVG 2), rejecting any non-fragment target.
				if attrLocal == "href" {
					val := strings.TrimSpace(attr.Value)
					if !svgSafeFragmentRefRe.MatchString(val) {
						stripped = appendUniqueReason(stripped, "external-href")
						continue
					}
					if !seenAttrs["href"] {
						cleanAttrs = append(cleanAttrs, xml.Attr{Name: xml.Name{Local: "href"}, Value: val})
						seenAttrs["href"] = true
						if localLower == "use" {
							useTargets = append(useTargets, strings.TrimPrefix(val, "#"))
						}
					}
					continue
				}

				if attrLocal == "style" {
					cleanStyle, hadStripped := sanitizeSVGStyleAttr(attr.Value)
					if hadStripped {
						stripped = appendUniqueReason(stripped, "unsafe-style")
					}
					if cleanStyle != "" && !seenAttrs["style"] {
						cleanAttrs = append(cleanAttrs, xml.Attr{Name: xml.Name{Local: "style"}, Value: cleanStyle})
						seenAttrs["style"] = true
					}
					continue
				}

				if !isSafeSVGURLReferences(attr.Value) {
					stripped = appendUniqueReason(stripped, "unsafe-url:"+attr.Name.Local)
					continue
				}

				outName := canonicalSVGAttrName(attrLocal)
				if attrLocal == "space" || attrLocal == "lang" {
					if attrSpace == "xml" || attrSpace == "http://www.w3.org/xml/1998/namespace" {
						outName = "xml:" + attrLocal
					} else if attrLocal == "space" {
						continue
					}
				}
				if seenAttrs[strings.ToLower(outName)] {
					continue
				}
				seenAttrs[strings.ToLower(outName)] = true

				if attrLocal == "id" {
					currentElemID = strings.TrimSpace(attr.Value)
					if localLower == "use" && currentElemID != "" {
						idsContainingUse[currentElemID] = true
					}
				}
				if openDepth == 0 {
					if attrLocal == "viewbox" && strings.TrimSpace(attr.Value) != "" {
						hasViewBox = true
					}
					if attrLocal == "aria-label" && rootAria == "" {
						rootAria = strings.TrimSpace(attr.Value)
					}
				}
				cleanAttrs = append(cleanAttrs, xml.Attr{
					Name:  xml.Name{Local: outName},
					Value: attr.Value,
				})
			}

			if err := enc.EncodeToken(xml.StartElement{
				Name: xml.Name{Local: canonName},
				Attr: cleanAttrs,
			}); err != nil {
				return nil, fmt.Errorf("encode SVG start element: %w", err)
			}

			openDepth++
			openTagName = append(openTagName, canonName)
			openTagIDs = append(openTagIDs, currentElemID)
			if openDepth == 2 && localLower == "title" && titleBuf.Len() == 0 {
				inTitle = true
			}
			if openDepth == 2 && localLower == "desc" && descBuf.Len() == 0 {
				inDesc = true
			}

		case xml.EndElement:
			if skipDepth > 0 {
				skipDepth--
				continue
			}
			if openDepth <= 0 || len(openTagName) == 0 {
				return nil, errors.New("unexpected closing tag in SVG")
			}
			canonName := openTagName[len(openTagName)-1]
			openTagName = openTagName[:len(openTagName)-1]
			openTagIDs = openTagIDs[:len(openTagIDs)-1]
			if err := enc.EncodeToken(xml.EndElement{Name: xml.Name{Local: canonName}}); err != nil {
				return nil, fmt.Errorf("encode SVG end element: %w", err)
			}
			if openDepth == 2 && strings.EqualFold(canonName, "title") {
				inTitle = false
			}
			if openDepth == 2 && strings.EqualFold(canonName, "desc") {
				inDesc = false
			}
			openDepth--
			if openDepth == 0 {
				rootClosed = true
			}

		case xml.CharData:
			if skipDepth > 0 {
				continue
			}
			if !seenRoot || rootClosed {
				if strings.TrimSpace(string(t)) != "" {
					return nil, errors.New("unexpected character data outside <svg> root")
				}
				continue
			}
			if inTitle {
				titleBuf.Write(t)
			}
			if inDesc {
				descBuf.Write(t)
			}
			if err := enc.EncodeToken(t.Copy()); err != nil {
				return nil, fmt.Errorf("encode SVG char data: %w", err)
			}
		}
	}

	if !seenRoot || !rootClosed {
		return nil, errors.New("incomplete <svg> document")
	}
	for _, targetID := range useTargets {
		if idsContainingUse[targetID] {
			return nil, fmt.Errorf("nested or cyclic <use> reference to #%s is forbidden in SVG", targetID)
		}
	}
	if err := enc.Flush(); err != nil {
		return nil, fmt.Errorf("flush sanitized SVG: %w", err)
	}

	title := strings.Join(strings.Fields(strings.TrimSpace(titleBuf.String())), " ")
	desc := strings.Join(strings.Fields(strings.TrimSpace(descBuf.String())), " ")
	alt := title
	if alt == "" {
		alt = rootAria
	}
	if alt == "" {
		alt = desc
	}
	if alt == "" {
		alt = "Vector figure"
	}

	return &SVGFigure{
		RawSVG:       trimmed,
		SanitizedSVG: out.String(),
		Title:        title,
		Description:  desc,
		AltText:      alt,
		HasViewBox:   hasViewBox,
		Stripped:     stripped,
	}, nil
}
