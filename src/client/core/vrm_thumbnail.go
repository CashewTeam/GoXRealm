package core

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"strings"
)

const (
	// MaxVRMThumbnailBytes caps embedded VRM thumbnail extraction at 8 MiB.
	MaxVRMThumbnailBytes = 8 * 1024 * 1024

	glbMagic       uint32 = 0x46546C67 // "glTF"
	glbVersion2    uint32 = 2
	glbChunkJSON   uint32 = 0x4E4F534A // "JSON"
	glbChunkBIN    uint32 = 0x004E4942 // "BIN\x00"
	maxGLBJSONSize uint32 = 32 * 1024 * 1024
)

type vrmThumbnailGLTF struct {
	BufferViews []struct {
		Buffer     int   `json:"buffer"`
		ByteOffset int64 `json:"byteOffset"`
		ByteLength int64 `json:"byteLength"`
	} `json:"bufferViews"`
	Images []struct {
		URI        string `json:"uri"`
		MimeType   string `json:"mimeType"`
		BufferView *int   `json:"bufferView"`
	} `json:"images"`
	Textures []struct {
		Source     *int `json:"source"`
		Extensions struct {
			EXTTextureWebP *struct {
				Source *int `json:"source"`
			} `json:"EXT_texture_webp"`
		} `json:"extensions"`
	} `json:"textures"`
	Extensions struct {
		VRMCVrm *struct {
			Meta *struct {
				ThumbnailImage *int `json:"thumbnailImage"`
			} `json:"meta"`
		} `json:"VRMC_vrm"`
		VRM *struct {
			Meta *struct {
				Texture *int `json:"texture"`
			} `json:"meta"`
		} `json:"VRM"`
	} `json:"extensions"`
}

// ExtractVRMThumbnailFromFile opens path and extracts its embedded VRM 0.x or VRM 1.0 thumbnail
// by seeking directly to the thumbnail slice without reading the entire VRM binary into memory.
func ExtractVRMThumbnailFromFile(path string) (imgBytes []byte, contentType string, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, "", false
	}
	defer f.Close()
	return ExtractVRMThumbnail(f)
}

// ExtractVRMThumbnail extracts the embedded VRM cover/thumbnail image from a GLB-formatted
// VRM 0.x (`extensions.VRM.meta.texture` -> `textures[i].source` -> `images[j]`) or
// VRM 1.0 (`extensions.VRMC_vrm.meta.thumbnailImage` -> `images[j]`) stream.
// It reads only the 12-byte GLB header, the JSON chunk, and the single target image bufferView
// (or `data:image/...;base64,...` URI), guarding bounds at MaxVRMThumbnailBytes (8 MiB).
func ExtractVRMThumbnail(rs io.ReadSeeker) (imgBytes []byte, contentType string, ok bool) {
	if rs == nil {
		return nil, "", false
	}
	if _, err := rs.Seek(0, io.SeekStart); err != nil {
		return nil, "", false
	}

	var hdr [20]byte
	if _, err := io.ReadFull(rs, hdr[:]); err != nil {
		return nil, "", false
	}
	magic := binary.LittleEndian.Uint32(hdr[0:4])
	version := binary.LittleEndian.Uint32(hdr[4:8])
	totalLen := binary.LittleEndian.Uint32(hdr[8:12])
	jsonLen := binary.LittleEndian.Uint32(hdr[12:16])
	jsonType := binary.LittleEndian.Uint32(hdr[16:20])

	if magic != glbMagic || version != glbVersion2 || jsonType != glbChunkJSON {
		return nil, "", false
	}
	if jsonLen == 0 || jsonLen > maxGLBJSONSize || uint64(20)+uint64(jsonLen) > uint64(totalLen) {
		return nil, "", false
	}

	jsonBuf := make([]byte, jsonLen)
	if _, err := io.ReadFull(rs, jsonBuf); err != nil {
		return nil, "", false
	}
	jsonTrimmed := bytes.TrimRight(jsonBuf, "\x00 \t\r\n")
	if len(jsonTrimmed) == 0 {
		return nil, "", false
	}

	var doc vrmThumbnailGLTF
	if err := json.Unmarshal(jsonTrimmed, &doc); err != nil {
		return nil, "", false
	}

	imgIdx := resolveVRMThumbnailImageIndex(&doc)
	if imgIdx < 0 || imgIdx >= len(doc.Images) {
		return nil, "", false
	}
	img := doc.Images[imgIdx]

	// Path A: Binary chunk bufferView (seek directly to target slice without reading full BIN chunk).
	if img.BufferView != nil && *img.BufferView >= 0 {
		bvIdx := *img.BufferView
		if bvIdx >= len(doc.BufferViews) {
			return nil, "", false
		}
		bv := doc.BufferViews[bvIdx]
		if bv.Buffer != 0 || bv.ByteOffset < 0 || bv.ByteLength <= 0 || bv.ByteLength > MaxVRMThumbnailBytes {
			return nil, "", false
		}

		binOffset, binLen, found := findGLBBinChunk(rs, int64(20)+int64(jsonLen), int64(totalLen))
		if !found {
			return nil, "", false
		}
		if bv.ByteOffset > binLen-bv.ByteLength {
			return nil, "", false
		}
		if _, err := rs.Seek(binOffset+bv.ByteOffset, io.SeekStart); err != nil {
			return nil, "", false
		}
		raw := make([]byte, bv.ByteLength)
		if _, err := io.ReadFull(rs, raw); err != nil {
			return nil, "", false
		}
		mime := detectVRMThumbnailMIME(raw, img.MimeType)
		if mime == "" {
			return nil, "", false
		}
		return raw, mime, true
	}

	// Path B: Embedded data:image/...;base64,... URI.
	uri := strings.TrimSpace(img.URI)
	if strings.HasPrefix(strings.ToLower(uri), "data:") {
		raw, dataMime, decodedOK := decodeDataURIThumbnail(uri)
		if !decodedOK {
			return nil, "", false
		}
		hint := dataMime
		if hint == "" {
			hint = img.MimeType
		}
		mime := detectVRMThumbnailMIME(raw, hint)
		if mime == "" {
			return nil, "", false
		}
		return raw, mime, true
	}

	return nil, "", false
}

func resolveVRMThumbnailImageIndex(doc *vrmThumbnailGLTF) int {
	if ext1 := doc.Extensions.VRMCVrm; ext1 != nil && ext1.Meta != nil && ext1.Meta.ThumbnailImage != nil {
		idx := *ext1.Meta.ThumbnailImage
		if idx >= 0 && idx < len(doc.Images) {
			return idx
		}
	}
	if ext0 := doc.Extensions.VRM; ext0 != nil && ext0.Meta != nil && ext0.Meta.Texture != nil {
		tIdx := *ext0.Meta.Texture
		if tIdx >= 0 && tIdx < len(doc.Textures) {
			tex := doc.Textures[tIdx]
			src := tex.Source
			if src == nil && tex.Extensions.EXTTextureWebP != nil {
				src = tex.Extensions.EXTTextureWebP.Source
			}
			if src != nil && *src >= 0 && *src < len(doc.Images) {
				return *src
			}
		}
	}
	return -1
}

func findGLBBinChunk(rs io.ReadSeeker, startOffset, totalLen int64) (dataOffset, dataLen int64, ok bool) {
	pos := startOffset
	var chHdr [8]byte
	for i := 0; i < 16 && pos+8 <= totalLen; i++ {
		if _, err := rs.Seek(pos, io.SeekStart); err != nil {
			return 0, 0, false
		}
		if _, err := io.ReadFull(rs, chHdr[:]); err != nil {
			return 0, 0, false
		}
		cLen := int64(binary.LittleEndian.Uint32(chHdr[0:4]))
		cType := binary.LittleEndian.Uint32(chHdr[4:8])
		dataStart := pos + 8
		if cLen < 0 || dataStart+cLen > totalLen {
			return 0, 0, false
		}
		if cType == glbChunkBIN {
			return dataStart, cLen, true
		}
		pos = dataStart + cLen
	}
	return 0, 0, false
}

func decodeDataURIThumbnail(uri string) ([]byte, string, bool) {
	const maxEncodedLen = (MaxVRMThumbnailBytes*4)/3 + 256
	if len(uri) > maxEncodedLen {
		return nil, "", false
	}
	comma := strings.IndexByte(uri, ',')
	if comma <= 5 {
		return nil, "", false
	}
	meta := uri[5:comma] // after "data:"
	payload := uri[comma+1:]

	parts := strings.Split(meta, ";")
	isBase64 := false
	mediaType := ""
	for i, p := range parts {
		t := strings.ToLower(strings.TrimSpace(p))
		if i == 0 && strings.Contains(t, "/") {
			mediaType = t
			continue
		}
		if t == "base64" {
			isBase64 = true
		}
	}
	if !isBase64 || payload == "" {
		return nil, "", false
	}
	cleaned := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '\n':
			return -1
		default:
			return r
		}
	}, payload)

	decoded, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(cleaned, "="))
		if err != nil {
			return nil, "", false
		}
	}
	if len(decoded) == 0 || len(decoded) > MaxVRMThumbnailBytes {
		return nil, "", false
	}
	return decoded, mediaType, true
}

func detectVRMThumbnailMIME(data []byte, declaredMime string) string {
	// Magic bytes take precedence over potentially inaccurate declared mimeType.
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return "image/png"
	}
	if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return "image/jpeg"
	}
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return "image/webp"
	}

	switch strings.ToLower(strings.TrimSpace(declaredMime)) {
	case "image/png":
		return "image/png"
	case "image/jpeg", "image/jpg":
		return "image/jpeg"
	case "image/webp":
		return "image/webp"
	default:
		return ""
	}
}
