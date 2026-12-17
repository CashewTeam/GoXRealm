package core

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func buildTestGLB(jsonStr string, binChunk []byte) []byte {
	jsonBytes := []byte(jsonStr)
	for len(jsonBytes)%4 != 0 {
		jsonBytes = append(jsonBytes, ' ')
	}
	totalLen := 12 + 8 + len(jsonBytes)
	hasBin := binChunk != nil
	var paddedBin []byte
	if hasBin {
		paddedBin = append([]byte(nil), binChunk...)
		for len(paddedBin)%4 != 0 {
			paddedBin = append(paddedBin, 0)
		}
		totalLen += 8 + len(paddedBin)
	}

	out := make([]byte, 0, totalLen)
	var hdr [20]byte
	binary.LittleEndian.PutUint32(hdr[0:4], glbMagic)
	binary.LittleEndian.PutUint32(hdr[4:8], glbVersion2)
	binary.LittleEndian.PutUint32(hdr[8:12], uint32(totalLen))
	binary.LittleEndian.PutUint32(hdr[12:16], uint32(len(jsonBytes)))
	binary.LittleEndian.PutUint32(hdr[16:20], glbChunkJSON)
	out = append(out, hdr[:]...)
	out = append(out, jsonBytes...)

	if hasBin {
		var bh [8]byte
		binary.LittleEndian.PutUint32(bh[0:4], uint32(len(paddedBin)))
		binary.LittleEndian.PutUint32(bh[4:8], glbChunkBIN)
		out = append(out, bh[:]...)
		out = append(out, paddedBin...)
	}
	return out
}

type countingReadSeeker struct {
	rs        *bytes.Reader
	bytesRead int
}

func (c *countingReadSeeker) Read(p []byte) (int, error) {
	n, err := c.rs.Read(p)
	c.bytesRead += n
	return n, err
}

func (c *countingReadSeeker) Seek(offset int64, whence int) (int64, error) {
	return c.rs.Seek(offset, whence)
}

func TestExtractVRMThumbnail_VRM0x_StreamingBufferView(t *testing.T) {
	pngThumb := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x01, 0x02, 0x03, 0x04}
	meshBefore := bytes.Repeat([]byte{0xAA}, 64*1024)
	animAfter := bytes.Repeat([]byte{0xBB}, 64*1024)

	bin := make([]byte, 0, len(meshBefore)+len(pngThumb)+len(animAfter))
	bin = append(bin, meshBefore...)
	thumbOffset := len(bin)
	bin = append(bin, pngThumb...)
	bin = append(bin, animAfter...)

	glb := buildTestGLB(`{
		"asset": {"version": "2.0"},
		"bufferViews": [
			{"buffer": 0, "byteOffset": 0, "byteLength": 65536},
			{"buffer": 0, "byteOffset": 65536, "byteLength": 12}
		],
		"images": [
			{"bufferView": 0, "mimeType": "image/png"},
			{"bufferView": 1}
		],
		"textures": [
			{"source": 0},
			{"source": 1}
		],
		"extensions": {
			"VRM": {
				"meta": {
					"title": "SampleVRM0",
					"texture": 1
				}
			}
		}
	}`, bin)
	if thumbOffset != 65536 {
		t.Fatalf("unexpected thumbOffset %d", thumbOffset)
	}

	crs := &countingReadSeeker{rs: bytes.NewReader(glb)}
	got, ct, ok := ExtractVRMThumbnail(crs)
	if !ok {
		t.Fatal("expected ExtractVRMThumbnail ok=true for VRM 0.x")
	}
	if ct != "image/png" {
		t.Fatalf("expected contentType image/png, got %q", ct)
	}
	if !bytes.Equal(got, pngThumb) {
		t.Fatalf("thumbnail bytes mismatch: got %x, want %x", got, pngThumb)
	}
	// Must NOT read the 128 KiB mesh/animation payload!
	if crs.bytesRead > 2048 {
		t.Fatalf("expected streaming seek (<2 KiB read), but read %d bytes out of %d", crs.bytesRead, len(glb))
	}
}

func TestExtractVRMThumbnail_VRM10_IndexZero_JPEGAndWebP(t *testing.T) {
	jpegBytes := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xFF, 0xD9}
	glbJPEG := buildTestGLB(`{
		"asset": {"version": "2.0"},
		"bufferViews": [{"buffer": 0, "byteOffset": 0, "byteLength": 13}],
		"images": [{"bufferView": 0, "mimeType": "image/jpg"}],
		"extensions": {
			"VRMC_vrm": {
				"specVersion": "1.0",
				"meta": {"name": "SampleVRM1", "thumbnailImage": 0}
			}
		}
	}`, jpegBytes)

	got, ct, ok := ExtractVRMThumbnail(bytes.NewReader(glbJPEG))
	if !ok || ct != "image/jpeg" || !bytes.Equal(got, jpegBytes) {
		t.Fatalf("VRM 1.0 JPEG failed: ok=%v ct=%q got=%x", ok, ct, got)
	}

	webpBytes := []byte{'R', 'I', 'F', 'F', 0x10, 0x00, 0x00, 0x00, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' '}
	glbWebP := buildTestGLB(`{
		"asset": {"version": "2.0"},
		"bufferViews": [{"buffer": 0, "byteOffset": 0, "byteLength": 16}],
		"images": [{"bufferView": 0}],
		"extensions": {
			"VRMC_vrm": {
				"specVersion": "1.0",
				"meta": {"name": "WebPVRM1", "thumbnailImage": 0}
			}
		}
	}`, webpBytes)

	gotW, ctW, okW := ExtractVRMThumbnail(bytes.NewReader(glbWebP))
	if !okW || ctW != "image/webp" || !bytes.Equal(gotW, webpBytes) {
		t.Fatalf("VRM 1.0 WebP failed: ok=%v ct=%q got=%x", okW, ctW, gotW)
	}
}

func TestExtractVRMThumbnail_DataURI_WithoutBinChunk(t *testing.T) {
	pngThumb := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0xCA, 0xFE}
	dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngThumb)
	glb := buildTestGLB(`{
		"asset": {"version": "2.0"},
		"images": [{"uri": "`+dataURI+`"}],
		"textures": [{"source": 0}],
		"extensions": {"VRM": {"meta": {"texture": 0}}}
	}`, nil)

	got, ct, ok := ExtractVRMThumbnail(bytes.NewReader(glb))
	if !ok || ct != "image/png" || !bytes.Equal(got, pngThumb) {
		t.Fatalf("data URI extraction failed: ok=%v ct=%q got=%x", ok, ct, got)
	}
}

func TestExtractVRMThumbnail_UnsetNegativeAndBoundsGuards(t *testing.T) {
	skinTex := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x99}

	// 1. UniVRM 0.x uses "texture": -1 when no cover is set -> MUST NOT grab textures[0]!
	glbNeg := buildTestGLB(`{
		"bufferViews": [{"buffer": 0, "byteOffset": 0, "byteLength": 9}],
		"images": [{"bufferView": 0, "mimeType": "image/png"}],
		"textures": [{"source": 0}],
		"extensions": {"VRM": {"meta": {"texture": -1}}}
	}`, skinTex)
	if _, _, ok := ExtractVRMThumbnail(bytes.NewReader(glbNeg)); ok {
		t.Fatal("expected ok=false when VRM 0.x meta.texture == -1")
	}

	// 2. Omitted meta.texture / meta.thumbnailImage -> MUST NOT default to index 0!
	glbOmitted := buildTestGLB(`{
		"bufferViews": [{"buffer": 0, "byteOffset": 0, "byteLength": 9}],
		"images": [{"bufferView": 0, "mimeType": "image/png"}],
		"textures": [{"source": 0}],
		"extensions": {"VRM": {"meta": {"title": "NoThumb"}}, "VRMC_vrm": {"meta": {"name": "NoThumb1"}}}
	}`, skinTex)
	if _, _, ok := ExtractVRMThumbnail(bytes.NewReader(glbOmitted)); ok {
		t.Fatal("expected ok=false when thumbnail index is omitted")
	}

	// 3. Oversized bufferView (> 8 MiB) rejected without allocation
	glbOversized := buildTestGLB(`{
		"bufferViews": [{"buffer": 0, "byteOffset": 0, "byteLength": 8388609}],
		"images": [{"bufferView": 0, "mimeType": "image/png"}],
		"extensions": {"VRMC_vrm": {"meta": {"thumbnailImage": 0}}}
	}`, skinTex)
	if _, _, ok := ExtractVRMThumbnail(bytes.NewReader(glbOversized)); ok {
		t.Fatal("expected ok=false when bufferView exceeds MaxVRMThumbnailBytes (8 MiB)")
	}

	// 4. Out-of-bounds byteOffset + byteLength > BIN chunk length
	glbOOB := buildTestGLB(`{
		"bufferViews": [{"buffer": 0, "byteOffset": 4, "byteLength": 9}],
		"images": [{"bufferView": 0, "mimeType": "image/png"}],
		"extensions": {"VRMC_vrm": {"meta": {"thumbnailImage": 0}}}
	}`, skinTex)
	if _, _, ok := ExtractVRMThumbnail(bytes.NewReader(glbOOB)); ok {
		t.Fatal("expected ok=false when bufferView slice exceeds BIN chunk")
	}

	// 5. Non-GLB bytes
	if _, _, ok := ExtractVRMThumbnail(bytes.NewReader([]byte("not-a-glb-file-at-all"))); ok {
		t.Fatal("expected ok=false for non-GLB data")
	}
}

func TestExtractVRMThumbnail_RealBundledSamplesIfPresent(t *testing.T) {
	candidates := []string{
		filepath.Clean(`E:\github\VRMLanGodot\assets\vrm\AvatarSample_A.vrm`),
		filepath.Clean(`E:\github\VRMLanGodot\assets\vrm\AvatarSample_C.vrm`),
	}
	tested := 0
	for _, p := range candidates {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		tested++
		img, ct, ok := ExtractVRMThumbnailFromFile(p)
		if !ok || len(img) == 0 {
			t.Fatalf("expected real VRM sample %s to yield embedded thumbnail, got ok=%v len=%d", p, ok, len(img))
		}
		if ct != "image/png" && ct != "image/jpeg" && ct != "image/webp" {
			t.Fatalf("unexpected contentType %q for %s", ct, p)
		}
	}
	if tested == 0 {
		t.Skip("bundled AvatarSample VRM files not present on this machine")
	}
}
