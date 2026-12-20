package core

import (
	"encoding/binary"
	"sync"

	"github.com/thesyncim/gopus"
)

const (
	voiceRate    = 16000
	voiceSamples = 320 // One 20 ms mono PCM16 frame.
)

type opusSender struct {
	mu      sync.Mutex
	encoder *gopus.Encoder
}

func (s *opusSender) encode(pcm []byte) []byte {
	if len(pcm) != voiceSamples*2 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.encoder == nil {
		enc, err := gopus.NewEncoder(gopus.EncoderConfig{SampleRate: voiceRate, Channels: 1, Application: gopus.ApplicationVoIP})
		if err != nil || enc.SetBitrate(24000) != nil || enc.SetComplexity(5) != nil {
			return nil
		}
		enc.SetVBR(false)
		s.encoder = enc
	}
	var samples [voiceSamples]int16
	for i := range samples {
		samples[i] = int16(binary.LittleEndian.Uint16(pcm[i*2:]))
	}
	packet := make([]byte, 128)
	n, err := s.encoder.EncodeInt16(samples[:], packet)
	if err != nil || n <= 0 {
		return nil
	}
	return packet[:n]
}

// The session read loop owns one decoder per remote speaker.
type opusReceivers map[uint32]*gopus.Decoder

func (r opusReceivers) decode(id uint32, packet []byte) []byte {
	if len(packet) == 0 || len(packet) > 128 {
		return nil
	}
	dec := r[id]
	if dec == nil {
		var err error
		dec, err = gopus.NewDecoder(gopus.DefaultDecoderConfig(voiceRate, 1))
		if err != nil {
			return nil
		}
		r[id] = dec
	}
	var samples [voiceSamples]int16
	n, err := dec.DecodeInt16(packet, samples[:])
	if err != nil || n != voiceSamples {
		return nil
	}
	pcm := make([]byte, n*2)
	for i, sample := range samples {
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(sample))
	}
	return pcm
}
