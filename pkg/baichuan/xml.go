package baichuan

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strconv"
)

const (
	maxLoginBody       = 64 << 10
	maxNonceBody       = 4 << 10
	maxNonceSize       = 128
	binaryExtensionXML = "<body><binaryData>1</binaryData></body>"
)

var binaryExtensionValue = 1

type loginEnvelope struct {
	XMLName xml.Name  `xml:"body"`
	User    loginUser `xml:"LoginUser"`
	Net     loginNet  `xml:"LoginNet"`
}

type loginUser struct {
	Version  string `xml:"version,attr"`
	Username string `xml:"userName"`
	Password string `xml:"password"`
	UserVer  int    `xml:"userVer"`
}

type loginNet struct {
	Version string `xml:"version,attr"`
	Type    string `xml:"type"`
	UDPPort int    `xml:"udpPort"`
}

type nonceEnvelope struct {
	Encryption *struct {
		Nonce string `xml:"nonce"`
	} `xml:"Encryption"`
}

type extension struct {
	BinaryData *int `xml:"binaryData"`
	EncryptLen *int `xml:"encryptLen"`
	CheckPos   *int `xml:"checkPos"`
}

type previewEnvelope struct {
	XMLName xml.Name `xml:"body"`
	Preview struct {
		Version string `xml:"version,attr"`
		Channel uint8  `xml:"channelId"`
		Handle  uint32 `xml:"handle"`
		Stream  Stream `xml:"streamType,omitempty"`
		PreRec  uint8  `xml:"preRec,omitempty"`
	} `xml:"Preview"`
}

func marshalDocument(value any) ([]byte, error) {
	body, err := xml.Marshal(value)
	if err != nil {
		return nil, err
	}
	doc := make([]byte, 0, len(xml.Header)+len(body))
	doc = append(doc, xml.Header...)
	return append(doc, body...), nil
}

func buildLogin(username, password, nonce string) ([]byte, error) {
	return marshalDocument(loginEnvelope{
		User: loginUser{
			Version:  "1.1",
			Username: modernMD5(username + nonce),
			Password: modernMD5(password + nonce),
			UserVer:  1,
		},
		Net: loginNet{Version: "1.1", Type: "LAN"},
	})
}

func parseNonce(body []byte) (string, error) {
	if len(body) > maxNonceBody {
		return "", fmt.Errorf("login nonce XML exceeds %d bytes", maxNonceBody)
	}
	var value nonceEnvelope
	if err := xml.Unmarshal(body, &value); err != nil {
		return "", fmt.Errorf("decode nonce XML: %w", err)
	}
	if value.Encryption == nil || value.Encryption.Nonce == "" {
		return "", fmt.Errorf("nonce missing from login response")
	}
	if len(value.Encryption.Nonce) > maxNonceSize {
		return "", fmt.Errorf("login nonce exceeds %d bytes", maxNonceSize)
	}
	return value.Encryption.Nonce, nil
}

func parseExtension(body []byte) (extension, error) {
	if len(body) == 0 {
		return extension{}, nil
	}
	if string(body) == binaryExtensionXML {
		return extension{BinaryData: &binaryExtensionValue}, nil
	}
	if value, ok := fastExtensionAtoi(body); ok {
		return value, nil
	}
	var value extension
	if err := xml.Unmarshal(body, &value); err != nil {
		return value, fmt.Errorf("decode extension XML: %w", err)
	}
	return value, nil
}

const extensionWhitespace = " \t\r\n"

// fastExtensionAtoi handles the common extension shape; misses retain XML semantics.
func fastExtensionAtoi(body []byte) (extension, bool) {
	const declaration = `<?xml version="1.0" encoding="UTF-8" ?>`
	body, _ = bytes.CutPrefix(body, []byte(declaration))
	body = bytes.TrimLeft(body, extensionWhitespace)
	var closeTag string
	for _, tag := range [...]struct{ open, close string }{
		{"<body>", "</body>"}, {`<body version="1.1">`, "</body>"},
		{"<Extension>", "</Extension>"}, {`<Extension version="1.1">`, "</Extension>"},
	} {
		if rest, ok := bytes.CutPrefix(body, []byte(tag.open)); ok {
			body, closeTag = rest, tag.close
			break
		}
	}
	if closeTag == "" {
		return extension{}, false
	}
	var values [3]int
	var seen uint8
	for {
		body = bytes.TrimLeft(body, extensionWhitespace)
		if rest, ok := bytes.CutPrefix(body, []byte(closeTag)); ok {
			if len(bytes.TrimLeft(rest, extensionWhitespace)) != 0 {
				return extension{}, false
			}
			var result extension
			owned := values
			for i, slot := range [...]**int{&result.BinaryData, &result.EncryptLen, &result.CheckPos} {
				if seen&(1<<i) != 0 {
					*slot = &owned[i]
				}
			}
			return result, true
		}
		name, digits, rest, ok := extensionElement(body)
		if !ok {
			return extension{}, false
		}
		body = rest
		index := -1
		switch string(name) {
		case "binaryData":
			index = 0
		case "encryptLen":
			index = 1
		case "checkPos":
			index = 2
		}
		value, err := strconv.Atoi(string(digits))
		if err != nil {
			return extension{}, false
		}
		if index >= 0 {
			bit := uint8(1 << index)
			if seen&bit != 0 {
				return extension{}, false
			}
			values[index], seen = value, seen|bit
		}
	}
}

func extensionElement(body []byte) (name, digits, rest []byte, ok bool) {
	if len(body) < 3 || body[0] != '<' {
		return nil, nil, nil, false
	}
	end := bytes.IndexByte(body, '>')
	if end < 2 || !extensionName(body[1:end]) {
		return nil, nil, nil, false
	}
	name, body = body[1:end], body[end+1:]
	end = bytes.IndexByte(body, '<')
	if end < 1 {
		return nil, nil, nil, false
	}
	digits, body = body[:end], body[end:]
	if len(body) < len(name)+3 || body[1] != '/' ||
		!bytes.Equal(body[2:len(name)+2], name) || body[len(name)+2] != '>' {
		return nil, nil, nil, false
	}
	return name, digits, body[len(name)+3:], true
}

func extensionName(name []byte) bool {
	for i, b := range name {
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b == '_' ||
			i > 0 && (b >= '0' && b <= '9' || b == '-' || b == '.') {
			continue
		}
		return false
	}
	return len(name) != 0
}

func buildPreview(channel uint8, stream Stream, handle uint32, seconds uint8) ([]byte, error) {
	value := previewEnvelope{}
	value.Preview.Version = "1.1"
	value.Preview.Channel = channel
	value.Preview.Handle = handle
	value.Preview.Stream = stream
	value.Preview.PreRec = seconds
	return marshalDocument(value)
}

func buildStopPreview(channel uint8, handle uint32) ([]byte, error) {
	return buildPreview(channel, "", handle, 0)
}
