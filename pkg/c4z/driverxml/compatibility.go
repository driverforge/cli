package driverxml

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
)

const minimumOSTag = "minimum_os_version"

// Compatibility describes the minimum OS and proxy types declared by driver.xml.
type Compatibility struct {
	MinimumOS string
	Proxies   []string
}

// ReadCompatibility reads Control4's top-level compatibility fields.
func ReadCompatibility(src []byte) (Compatibility, error) {
	var data struct {
		XMLName   xml.Name `xml:"devicedata"`
		MinimumOS string   `xml:"minimum_os_version"`
		Proxies   []string `xml:"proxies>proxy"`
	}
	if err := xml.Unmarshal(src, &data); err != nil {
		return Compatibility{}, fmt.Errorf("driver.xml: reading compatibility: %w", err)
	}
	proxies := make([]string, 0, len(data.Proxies))
	for _, value := range data.Proxies {
		if p := strings.TrimSpace(value); p != "" {
			proxies = append(proxies, p)
		}
	}
	return Compatibility{MinimumOS: strings.TrimSpace(data.MinimumOS), Proxies: proxies}, nil
}

// WriteMinimumOS sets a top-level minimum_os_version in the packaged XML.
// Token offsets keep the authored formatting and ignore nested elements and
// comments that happen to have the same spelling.
func WriteMinimumOS(src []byte, version string) ([]byte, error) {
	decoder := xml.NewDecoder(bytes.NewReader(src))
	depth, insert := 0, 0
	var escaped bytes.Buffer
	if err := xml.EscapeText(&escaped, []byte(version)); err != nil {
		return nil, fmt.Errorf("driver.xml: encoding minimum OS: %w", err)
	}
	for {
		before := int(decoder.InputOffset())
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("driver.xml: writing minimum OS: %w", err)
		}
		switch element := token.(type) {
		case xml.StartElement:
			depth++
			if depth == 1 && element.Name.Local == "devicedata" {
				insert = int(decoder.InputOffset())
			}
			if depth == 2 && element.Name.Local == minimumOSTag {
				if err := decoder.Skip(); err != nil {
					return nil, fmt.Errorf("driver.xml: reading minimum OS element: %w", err)
				}
				return splice(src, before, int(decoder.InputOffset()), minimumOSElement(escaped.String())), nil
			}
		case xml.EndElement:
			depth--
		}
	}
	if insert == 0 || bytes.HasSuffix(src[:insert], []byte("/>")) {
		return nil, fmt.Errorf("driver.xml: expected a devicedata element with contents")
	}
	newline := "\n"
	if bytes.Contains(src, []byte("\r\n")) {
		newline = "\r\n"
	}
	return splice(src, insert, insert, append([]byte(newline+"  "), minimumOSElement(escaped.String())...)), nil
}

func minimumOSElement(value string) []byte {
	return []byte("<" + minimumOSTag + ">" + value + "</" + minimumOSTag + ">")
}
