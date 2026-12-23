package opl2

import (
	"reflect"
	"testing"
)

func melodicChip(bank, slot uint32, stereo bool) *Chip {
	chip := NewChip(49716, stereo)
	if stereo {
		chip.WriteReg(0x105, 1)
	}

	chip.WriteReg(1, 0x20)
	mod := bank*256 + slot/3*8 + slot%3
	for _, op := range []uint32{mod, mod + 3} {
		chip.WriteReg(0x20+op, 0x21)
		chip.WriteReg(0x40+op, 0)
		chip.WriteReg(0x60+op, 0xf1)
		chip.WriteReg(0x80+op, 0x05)
		chip.WriteReg(0xe0+op, 0)
	}

	channel := bank*256 + slot
	chip.WriteReg(0xc0+channel, 0x30)
	chip.WriteReg(0xa0+channel, 0x44)
	chip.WriteReg(0xb0+channel, 0x32)
	return chip
}

func captureMelodic(t *testing.T, chip *Chip, stereo bool) []int32 {
	t.Helper()
	frames := make([]int32, 1024)
	if stereo {
		chip.GenerateBlock3(512, frames)
	} else {
		chip.GenerateBlock2(512, frames[:512])
		frames = frames[:512]
	}

	for _, value := range frames {
		if value != frames[0] {
			return frames
		}
	}

	t.Fatal("constant chip output")
	return nil
}

func TestMelodicSlots(t *testing.T) {
	for bank := uint32(0); bank < 2; bank++ {
		var first []int32
		for slot := uint32(0); slot < 9; slot++ {
			chip := melodicChip(bank, slot, bank != 0)
			channel := chip.GetChannelByIndex(bank*16 + slot)
			mod := bank*32 + slot/3*8 + slot%3
			if chip.GetOperatorByIndex(mod) != &channel.op[0] || chip.GetOperatorByIndex(mod+3) != &channel.op[1] {
				t.Fatalf("bank %d slot %d: wrong operator",
					bank,
					slot)
			}

			frames := captureMelodic(t, chip, bank != 0)
			if first == nil {
				first = frames
			} else if !reflect.DeepEqual(first, frames) {
				t.Fatalf("bank %d slot %d differs",
					bank,
					slot)
			}
		}
	}
}

func TestMelodicPitchAndScale(t *testing.T) {
	chip := melodicChip(0, 8, false)
	chip.WriteReg(0x52, 0x4d)
	chip.WriteReg(0x55, 0x97)
	channel := chip.GetChannelByIndex(8)
	for _, block := range []uint32{3, 4, 5, 6} {
		chip.WriteReg(0xb8, byte(0x22|block<<2))
		pitch := block<<10 | 580
		base := int32(block*32) - 24
		if channel.chanData&0x1fff != pitch || !channel.GetKeyOn() || channel.op[0].totalLevel != 13*4+base/2 || channel.op[1].totalLevel != 23*4+base/4 {
			t.Fatalf("slot 8 block %d pitch %x TL %d/%d",
				block,
				channel.chanData,
				channel.op[0].totalLevel,
				channel.op[1].totalLevel)
		}
	}

	chip.WriteReg(0xb8, 0x1a)
	if channel.GetKeyOn() || channel.chanData&0x1fff != 6<<10|580 {
		t.Fatal("slot eight release changed pitch")
	}
}

func TestOpalAttack(t *testing.T) {
	chip := NewOpal(49716)
	chip.WriteReg(0x60, 0xc0)
	chip.WriteReg(0xb0, 0x20)
	for frame, want := range []int16{511, 447, 447, 391, 391, 342} {
		chip.Output()
		if got := chip.Op[0].EnvelopeLevel; got != want {
			t.Fatalf("frame %d: attenuation %d, want %d",
				frame,
				got,
				want)
		}
	}
}

func TestMelodicEnvelope(t *testing.T) {
	chip := NewChip(49716, false)
	op := chip.GetOperatorByIndex(0)
	op.Prepare(chip)
	op.KeyOn(1)
	for frame := 0; frame < 4096; frame++ {
		if op.ForwardVolume() != 511 || op.volume != 511 {
			t.Fatal("attack zero moved")
		}
	}

	op.KeyOff(1)
	op.Write60(chip, 0xff)
	op.Write80(chip, 0x1f)
	op.KeyOn(1)
	if op.state != OperatorStateDecay || op.volume != 0 {
		t.Fatal("instant attack")
	}

	for frame, want := range []int{0, 4, 12, 16, 24} {
		if got := op.ForwardVolume(); got != want {
			t.Fatalf("transition %d: %d want %d",
				frame,
				got,
				want)
		}
	}

	op.KeyOff(1)
	op.Write60(chip, 0xc0)
	op.KeyOn(1)
	if got := op.ForwardVolume(); got != 28 || op.volume != 24 {
		t.Fatalf("rekey %d -> %d",
			got,
			op.volume)
	}

	for _, ksr := range []bool{false, true} {
		chip := NewChip(49716, false)
		if ksr {
			chip.WriteReg(0x20, 0x10)
		}

		chip.WriteReg(0x60, 0x80)
		chip.WriteReg(0xb0, 0x32)
		op := chip.GetOperatorByIndex(0)
		op.Prepare(chip)
		first := 16
		if ksr {
			first = 4
		}

		for frame := 0; frame <= first; frame++ {
			if got := op.ForwardVolume(); got != 511 {
				t.Fatalf("early attack %d: %d",
					frame,
					got)
			}
		}

		if op.volume != 447 {
			t.Fatalf("ksr=%t attack level %d",
				ksr,
				op.volume)
		}
	}
}

func TestMelodicLFO(t *testing.T) {
	for _, deep := range []bool{false, true} {
		chip := melodicChip(0, 0, false)
		chip.WriteReg(0x20, 0xe1)
		chip.WriteReg(0xa0, 0xc4)
		if deep {
			chip.WriteReg(0xbd, 0xc0)
		}

		mod, car := chip.GetOperatorByIndex(0), chip.GetOperatorByIndex(3)
		for frame := 0; frame < 13441; frame++ {
			chip.GenerateBlock2(1, nil)
			level := frame / 256
			if frame > 6720 {
				level = (13440 - frame) / 256
			}

			depth := 5
			if !deep {
				level >>= 2
				depth >>= 1
			}

			if mod.currentLevel != level || car.currentLevel != 0 {
				t.Fatalf("frame %d tremolo %d/%d want %d/0",
					frame,
					mod.currentLevel,
					car.currentLevel,
					level)
			}

			steps := [8]int{0, depth / 2, depth, depth / 2, 0, -depth / 2, -depth, -depth / 2}
			want := (708 + steps[frame/1024%8]) * 16 * int(mod.freqMul)
			if mod.waveCurrent != want {
				t.Fatalf("frame %d vibrato: %d want %d",
					frame,
					mod.waveCurrent,
					want)
			}
		}
	}

	var reference []int32
	for _, split := range []int{15000, 1, 6719, 223} {
		chip := melodicChip(0, 0, false)
		chip.WriteReg(0x23, 0xe1)
		chip.WriteReg(0xbd, 0xc0)
		out := make([]int32, 15000)
		for pos := 0; pos < len(out); pos += split {
			end := pos + split
			if end > len(out) {
				end = len(out)
			}

			chip.GenerateBlock2(uint(end-pos), out[pos:end])
		}

		if reference == nil {
			reference = out
		} else if !reflect.DeepEqual(reference, out) {
			t.Fatalf("LFO differs at split %d",
				split)
		}
	}

	chip := NewChip(49716, false)
	chip.GenerateBlock2(2048, nil)
	chip.ForwardLFO(1)
	if chip.vibratoPhase != 2 {
		t.Fatalf("silent phase %d",
			chip.vibratoPhase)
	}
}

func TestMelodicTiming(t *testing.T) {
	for setting := byte(0); setting < 16; setting++ {
		chip, reference := melodicChip(0, 0, false), melodicChip(0, 0, false)
		chip.WriteReg(0xc0, setting)
		chip.WriteReg(0x20, 0x23)
		reference.WriteReg(0x20, 0x23)
		mod, car := reference.GetOperatorByIndex(0), reference.GetOperatorByIndex(3)
		mod.Prepare(reference)
		car.Prepare(reference)
		previous, latest := 0, 0
		negative := false
		for frame := 0; frame < 2304; frame++ {
			if frame == 503 {
				for _, current := range []*Chip{chip, reference} {
					current.WriteReg(0xb0, 0x12)
					current.WriteReg(0xb0, 0x32)
				}
			}

			var out [1]int32
			chip.GenerateBlock2(1, out[:])
			feedback := 0
			if depth := setting >> 1; depth != 0 {
				feedback = (previous + latest) >> (9 - depth)
			}

			negative = negative || previous+latest < 0
			previous, latest = latest, mod.GetSample(feedback)
			var want int
			if setting&1 == 0 {
				want = car.GetSample(latest)
			} else {
				want = latest + car.GetSample(0)
			}

			if int(out[0]) != want {
				t.Fatalf("C0=%d frame %d: %d want %d",
					setting,
					frame,
					out[0],
					want)
			}
		}

		if !negative {
			t.Fatal("no negative modulation history")
		}
	}
}

func TestMelodicWaveforms(t *testing.T) {
	for _, stereo := range []bool{false, true} {
		limit := 4
		if stereo {
			limit = 8
		}
		for _, reg := range []uint32{0xe0, 0xe3} {
			var signals [][]int32
			for wave := 0; wave < limit; wave++ {
				chip := melodicChip(0, 0, stereo)
				chip.WriteReg(reg, byte(wave))
				frames := captureMelodic(t, chip, stereo)
				for other, prior := range signals {
					if reflect.DeepEqual(frames, prior) {
						t.Fatalf("register %x wave %d matches %d",
							reg,
							wave,
							other)
					}
				}

				signals = append(signals, frames)
				chip.WriteReg(reg, 0)
				if chip.GetOperatorByIndex(reg-0xe0).regE0 != 0 {
					t.Fatal("wave reset failed")
				}

				control := melodicChip(0, 0, stereo)
				captureMelodic(t, control, stereo)
				if !reflect.DeepEqual(captureMelodic(t, chip, stereo), captureMelodic(t, control, stereo)) {
					t.Fatalf("wave %d register %x did not return to sine",
						wave,
						reg)
				}
			}
		}
	}
}
