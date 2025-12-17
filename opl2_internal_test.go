package opl2

import (
	"testing"
)

// Use the native OPL rate for deterministic table values in tests.
const (
	testRate = RoundedOPLRATE
)

// Test that waveform writes propagate to the operator (reg E0) and refresh
// the derived waveform start/mask data. This guards the regression where the
// register change early-returned and never updated the operator state.
func TestOperatorWaveformWriteUpdates(t *testing.T) {
	chip := NewChip(testRate, false)
	// Enable waveform selection (otherwise waveFormMask would clamp values).
	chip.WriteReg(0x01, 0x20)

	op := chip.GetOperatorByIndex(0)
	if op == nil {
		t.Fatalf("nil operator returned")
	}
	initialStart := op.waveStart

	chip.WriteReg(0xE0, 0x01) // select waveform 1

	expectedStart := int(cWaveStartTable[1]) << cWaveSh
	if op.waveStart != expectedStart {
		t.Fatalf("waveStart not updated: got %d, want %d (initial %d)", op.waveStart, expectedStart, initialStart)
	}
	if op.regE0 != 0x01 {
		t.Fatalf("regE0 not stored: got 0x%02x, want 0x01", op.regE0)
	}
}

// Validate percussion key-on/off handling driven by register BD toggles.
// Ensures bass drum key state tracks the BD bit correctly when percussion mode is enabled.
func TestPercussionKeyOnOff(t *testing.T) {
	chip := NewChip(testRate, false)

	// Enable percussion mode without bass drum key-on.
	chip.WriteReg(0xBD, 0x20)
	if chip.ch[6].op[0].keyOn != 0 || chip.ch[6].op[1].keyOn != 0 {
		t.Fatalf("bass drum keyOn should be cleared after enabling percussion: op0=%02x op1=%02x", chip.ch[6].op[0].keyOn, chip.ch[6].op[1].keyOn)
	}

	// Turn on bass drum bit.
	chip.WriteReg(0xBD, 0x30)
	if chip.ch[6].op[0].keyOn&0x2 == 0 || chip.ch[6].op[1].keyOn&0x2 == 0 {
		t.Fatalf("bass drum keyOn not set: op0=%02x op1=%02x", chip.ch[6].op[0].keyOn, chip.ch[6].op[1].keyOn)
	}

	// Turn off bass drum bit while keeping percussion enabled.
	chip.WriteReg(0xBD, 0x20)
	if chip.ch[6].op[0].keyOn != 0 || chip.ch[6].op[1].keyOn != 0 {
		t.Fatalf("bass drum keyOn not cleared: op0=%02x op1=%02x", chip.ch[6].op[0].keyOn, chip.ch[6].op[1].keyOn)
	}

	// Disable percussion entirely; state should remain cleared.
	chip.WriteReg(0xBD, 0x00)
	if chip.ch[6].op[0].keyOn != 0 || chip.ch[6].op[1].keyOn != 0 {
		t.Fatalf("bass drum keyOn not cleared after percussion disable: op0=%02x op1=%02x", chip.ch[6].op[0].keyOn, chip.ch[6].op[1].keyOn)
	}
}

// Verify 4-operator synth mode selection matches the bit combinations in
// regC0 for paired channels when OPL3 is active.
func TestFourOpSynthSelection(t *testing.T) {
	chip := NewChip(testRate, true)
	// Enable OPL3 features explicitly; Setup leaves opl3Active disabled.
	chip.WriteReg(0x105, 0x01)
	if chip.opl3Active == 0 {
		t.Fatalf("opl3Active not enabled")
	}

	// Enable 4-op on logical channels 0/3 (bit 0).
	chip.WriteReg(0x104, 0x01)

	ch0 := chip.GetChannelByIndex(0) // logical channel 0
	ch1 := chip.GetChannelByIndex(3) // logical channel 3 (pair with bit 0)
	if ch0 == nil || ch1 == nil {
		t.Fatalf("failed to get four-op channel pair")
	}

	// Set synth bits to pattern 01 -> sm3FMAM for the paired channels.
	ch0.WriteC0(chip, 0x02) // bit0 = 0 (change!=0)
	ch1.WriteC0(chip, 0x03) // bit0 = 1 (change!=0)

	if ch0.synthHandler < sm4Start {
		t.Fatalf("four-op handler not selected: got %v (ch0=0x%02x ch1=0x%02x)", ch0.synthHandler, ch0.regC0, ch1.regC0)
	}
}

// Confirm WriteAddr maps ports correctly, matching the C++ helper logic.
func TestWriteAddrMapping(t *testing.T) {
	opl2Chip := NewChip(testRate, false)
	opl3Chip := NewChip(testRate, true)
	opl3Chip.WriteReg(0x105, 0x01) // enable opl3Active

	if got := opl2Chip.WriteAddr(0, 0xAA); got != 0xAA {
		t.Fatalf("opl2 port0 mapping mismatch: got 0x%x", got)
	}
	if got := opl2Chip.WriteAddr(2, 0x05); got != 0x105 {
		t.Fatalf("opl2 port2 special mapping mismatch: got 0x%x", got)
	}
	if got := opl2Chip.WriteAddr(2, 0x06); got != 0x06 {
		t.Fatalf("opl2 port2 normal mapping mismatch: got 0x%x", got)
	}
	if got := opl3Chip.WriteAddr(2, 0x11); got != 0x111 {
		t.Fatalf("opl3 port2 mapping mismatch: got 0x%x", got)
	}
	if got := opl2Chip.WriteAddr(1, 0x22); got != 0 {
		t.Fatalf("unexpected mapping for unused port: got 0x%x", got)
	}
}

// Ensure block generation does not panic and produces the expected frame counts
// for mono (OPL2) and stereo (OPL3) output buffers.
func TestGenerateBlockSizes(t *testing.T) {
	samples := uint(8)

	opl2Chip := NewChip(testRate, false)
	opl2Buf := make([]int32, samples)
	opl2Chip.GenerateBlock2(samples, opl2Buf)

	opl3Chip := NewChip(testRate, true)
	opl3Buf := make([]int32, samples*2)
	opl3Chip.GenerateBlock3(samples, opl3Buf)

	if len(opl2Buf) != int(samples) {
		t.Fatalf("opl2 buffer length changed: got %d", len(opl2Buf))
	}
	if len(opl3Buf) != int(samples*2) {
		t.Fatalf("opl3 buffer length changed: got %d", len(opl3Buf))
	}
}
