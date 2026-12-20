package opl2

// This file is a Pure Go conversion of dbopl.h/.cpp

/*
 *  Copyright (C) 2002-2013  The DOSBox Team
 *
 *  This program is free software; you can redistribute it and/or modify
 *  it under the terms of the GNU General Public License as published by
 *  the Free Software Foundation; either version 2 of the License, or
 *  (at your option) any later version.
 *
 *  This program is distributed in the hope that it will be useful,
 *  but WITHOUT ANY WARRANTY; without even the implied warranty of
 *  MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 *  GNU General Public License for more details.
 *
 *  You should have received a copy of the GNU General Public License
 *  along with this program; if not, write to the Free Software
 *  Foundation, Inc., 59 Temple Place - Suite 330, Boston, MA 02111-1307, USA.
 */

/*
	DOSBox implementation of a combined Yamaha YMF262 and Yamaha YM3812 emulator.
	Enabling the opl3 bit will switch the emulator to stereo opl3 output instead of regular mono opl2
	Except for the table generation it's all integer math
	Can choose different types of generators, using muls and bigger tables, try different ones for slower platforms
	The generation was based on the MAME implementation but tried to have it use less memory and be faster in general
	MAME uses much bigger envelope tables and this will be the biggest cause of it sounding different at times

	//TODO Don't delay first operator 1 sample in opl3 mode
	//TODO Maybe not use class method pointers but a regular function pointers with operator as first parameter
	//TODO Fix panning for the Percussion channels, would any opl3 player use it and actually really change it though?
	//TODO Check if having the same accuracy in all frequency multipliers sounds better or not

	//DUNNO Keyon in 4op, switch to 2op without keyoff.
*/

// Masks for operator 20 values
const (
	cMaskKSR     = 0x10
	cMaskSustain = 0x20
	cMaskVibrato = 0x40
	cMaskTremolo = 0x80
)

// OperatorState is a state of the operator's envelope
type OperatorState uint8

const (
	// OperatorStateOff is the OFF state of the operator envelope
	OperatorStateOff = OperatorState(iota)
	// OperatorStateRelease is the RELEASE state of the operator envelope
	OperatorStateRelease
	// OperatorStateSustain is the SUSTAIN state of the operator envelope
	OperatorStateSustain
	// OperatorStateDecay is the DECAY state of the operator envelope
	OperatorStateDecay
	// OperatorStateAttack is the ATTACK state of the operator envelope
	OperatorStateAttack
)

type volumeHandler func() int

// Operator is an OPL2/3 channel operator
type Operator struct {
	waveHandler waveHandler //Routine that generate a wave

	waveBase  []int16
	waveMask  int
	waveStart int

	waveIndex   int //WAVE_BITS shifted counter of the frequency index
	waveAdd     int //The base frequency without vibrato
	waveCurrent int //waveAdd + vibratao

	chanData     uint32 //Frequency/octave and derived data coming from whatever channel controls this
	freqMul      uint32 //Scale channel frequency with this, TODO maybe remove?
	sustainLevel int32  //When stopping at sustain level stop here
	totalLevel   int32  //totalLevel is added to every generated volume
	currentLevel int    //totalLevel + tremolo
	volume       int32  //The currently active volume

	clock, outputRate uint64
	rateIndex         uint32 //Current position of the evenlope

	rateZero uint8 //int for the different states of the envelope having no changes
	keyOn    uint8 //Bitmask of different values that can generate keyon
	//Registers, also used to check for changes
	reg20, reg40, reg60, reg80, regE0 uint8
	//Active part of the envelope we're in
	state OperatorState
	//0xff when tremolo is enabled
	tremoloMask uint8
	//Strength of the vibrato
	vibStrength uint8
	//Keep track of the calculated KSR so we can check for changes
	ksr uint8
}

// NewOperator creates a new OPL2/3 channel operator
func NewOperator() *Operator {
	o := Operator{}
	o.SetupOperator()

	return &o
}

// SetupOperator sets up a channel operator to defaults
func (o *Operator) SetupOperator() {
	o.SetState(OperatorStateOff)
	o.outputRate = chipClock
	o.rateZero = (1 << OperatorStateOff)
	o.sustainLevel = cEnvMax
	o.currentLevel = cEnvMax
	o.totalLevel = cEnvMax
	o.volume = cEnvMax
}

// UpdateAttack updates the attack rate on the envelope
// We zero out when rate == 0
func (o *Operator) UpdateAttack(chip *Chip) {
	rate := uint8(o.reg60 >> 4)
	if rate != 0 {
		o.rateZero &^= uint8(1 << OperatorStateAttack)
	} else {
		o.rateZero |= (1 << OperatorStateAttack)
	}
}

// UpdateDecay updates the decay rate on the envelope
func (o *Operator) UpdateDecay(chip *Chip) {
	rate := uint8(o.reg60 & 0xf)
	if rate != 0 {
		o.rateZero &^= uint8(1 << OperatorStateDecay)
	} else {
		o.rateZero |= (1 << OperatorStateDecay)
	}
}

// UpdateRelease updates the release rate on the envelope
func (o *Operator) UpdateRelease(chip *Chip) {
	rate := uint8(o.reg80 & 0xf)
	if rate != 0 {
		o.rateZero &^= uint8(1 << OperatorStateRelease)
		if (o.reg20 & cMaskSustain) == 0 {
			o.rateZero &^= uint8(1 << OperatorStateSustain)
		}
	} else {
		o.rateZero |= (1 << OperatorStateRelease)
		if (o.reg20 & cMaskSustain) == 0 {
			o.rateZero |= (1 << OperatorStateSustain)
		}
	}
}

// UpdateAttenuation updates the attenuation on the operator
func (o *Operator) UpdateAttenuation() {
	base := o.chanData >> cShiftKSLBase
	kslBase := uint8(base)
	tl := int32(o.reg40) & 0x3f
	kslShift := cKslShiftTable[o.reg40>>6]
	//Make sure the attenuation goes to the right bits
	o.totalLevel = tl << (cEnvBits - 7) //Total level goes 2 bits below max
	baseShift := int32(kslBase) << cEnvExtra
	o.totalLevel += baseShift >> kslShift
}

// UpdateFrequency updates the frequency on the operator
func (o *Operator) UpdateFrequency() {
	freq := uint32(o.chanData & ((1 << 10) - 1))
	block := uint32((o.chanData >> 10) & 0xff)
	if cWavePrecision != 0 {
		block = 7 - block
		o.waveAdd = int(freq*o.freqMul) >> block
	} else {
		o.waveAdd = int(freq*o.freqMul) << block
	}

	if (o.reg20 & cMaskVibrato) != 0 {
		o.vibStrength = (uint8)(freq >> 7)

	} else {
		o.vibStrength = 0
	}
}

// UpdateRates updates the envelope rates on the operator
func (o *Operator) UpdateRates(chip *Chip) {
	//Mame seems to reverse this where enabling ksr actually lowers
	//the rate, but pdf manuals says otherwise?
	newKsr := uint8((uint8)((o.chanData >> cShiftKeyCode) & 0xff))
	if (o.reg20 & cMaskKSR) == 0 {
		newKsr >>= 2
	}

	if o.ksr == newKsr {
		return
	}

	o.ksr = newKsr
	o.UpdateAttack(chip)
	o.UpdateDecay(chip)
	o.UpdateRelease(chip)
}

// RateForward increments the operator's internal indexes
func (o *Operator) RateForward(add uint32) int32 {
	o.rateIndex += add
	ret := int32(o.rateIndex >> cRateSh)
	o.rateIndex = o.rateIndex & cRateMask
	return ret
}

// ForwardVolume updates the operator's current volume
func (o *Operator) ForwardVolume() int {
	level := int(o.volume)
	tick := o.clock / o.outputRate
	o.clock += chipClock
	for end := o.clock / o.outputRate; tick < end; tick++ {
		o.stepEnvelope(tick)
	}

	if o.state == OperatorStateOff {
		return cEnvMax
	}

	return o.currentLevel + level
}

// ForwardWave updates the operator's current waveform
func (o *Operator) ForwardWave() uint {
	o.waveIndex += o.waveCurrent
	return uint(o.waveIndex) >> cWaveSh
}

// Write20 writes data to register 0x20 on the operator
func (o *Operator) Write20(chip *Chip, val uint8) {
	change := uint8((o.reg20 ^ val))
	if change == 0 {
		return
	}
	o.reg20 = val
	//Shift the tremolo bit over the entire register, saved a branch, YES!
	o.tremoloMask = 0 - (val >> 7)
	//Update specific features based on changes
	if (change & cMaskKSR) != 0 {
		o.UpdateRates(chip)
	}
	//With sustain enable the volume doesn't change
	if (o.reg20&cMaskSustain) != 0 || o.reg80&15 == 0 {
		o.rateZero |= (1 << OperatorStateSustain)
	} else {
		o.rateZero &^= uint8(1 << OperatorStateSustain)
	}
	//Frequency multiplier or vibrato changed
	if (change & (0xf | cMaskVibrato)) != 0 {
		o.freqMul = chip.freqMul[val&0xf]
		o.UpdateFrequency()
	}
}

// Write40 writes data to register 0x40 on the operator
func (o *Operator) Write40(chip *Chip, val uint8) {
	if (o.reg40 ^ val) == 0 {
		return
	}
	o.reg40 = val
	o.UpdateAttenuation()
}

// Write60 writes data to register 0x60 on the operator
func (o *Operator) Write60(chip *Chip, val uint8) {
	change := uint8(o.reg60 ^ val)
	o.reg60 = val
	if (change & 0x0f) != 0 {
		o.UpdateDecay(chip)
	}
	if (change & 0xf0) != 0 {
		o.UpdateAttack(chip)
	}
}

// Write80 writes data to register 0x80 on the operator
func (o *Operator) Write80(chip *Chip, val uint8) {
	change := uint8((o.reg80 ^ val))
	if change == 0 {
		return
	}
	o.reg80 = val
	sustain := uint8(val >> 4)
	//Turn 0xf into 0x1f
	sustain |= (sustain + 1) & 0x10
	o.sustainLevel = int32(sustain) << (cEnvBits - 5)
	if (change & 0x0f) != 0 {
		o.UpdateRelease(chip)
	}
}

// WriteE0 writes data to register 0xE0 on the operator
func (o *Operator) WriteE0(chip *Chip, val uint8) {
	//in opl3 mode you can always selet 7 waveforms regardless of waveformselect
	waveForm := uint8(val & (uint8(0x3&chip.waveFormMask) | (0x7 & uint8(chip.opl3Active))))
	o.regE0 = val
	if cDBOPLWave == cWaveHandler {
		o.waveHandler = waveHandlerTable[waveForm]
	} else {
		o.waveBase = cWaveTable[cWaveBaseTable[waveForm]:]
		o.waveStart = int(cWaveStartTable[waveForm]) << cWaveSh
		o.waveMask = int(cWaveMaskTable[waveForm])
	}
}

// SetState sets the current operator envelope state
func (o *Operator) SetState(s OperatorState) {
	o.state = s
}

func (o *Operator) envelopeStep(rate uint8, tick uint64) int32 {
	if rate == 0 {
		return 0
	}

	combined := rate*4 + o.ksr
	high := combined >> 2
	step := int32(1)
	if high < 12 {
		shift := 12 - high
		if tick&((1<<shift)-1) != 0 {
			return 0
		}

		tick >>= shift
	} else {
		step <<= high - 12
	}

	half := [4]uint8{0x55, 0x45, 0x11, 0x01}
	return step >> ((half[combined&3] >> (tick & 7)) & 1)
}

func (o *Operator) stepEnvelope(tick uint64) {
	switch o.state {
	case OperatorStateAttack:
		o.volume += (^o.volume * o.envelopeStep(o.reg60>>4, tick)) >> 3
		if o.volume <= 0 {
			o.volume = 0
			o.SetState(OperatorStateDecay)
		}

	case OperatorStateDecay:
		o.volume += o.envelopeStep(o.reg60&15, tick)
		if o.volume >= o.sustainLevel {
			o.volume = o.sustainLevel
			o.SetState(OperatorStateSustain)
		}

	case OperatorStateSustain:
		if o.reg20&cMaskSustain != 0 {
			return
		}

		fallthrough
	case OperatorStateRelease:
		o.volume += o.envelopeStep(o.reg80&15, tick)
		if o.volume >= cEnvMax {
			o.volume = cEnvMax
			o.SetState(OperatorStateOff)
		}
	}
}

// Silent returns true if the operator is currently silent
func (o *Operator) Silent() bool {
	if !envSilent(int(o.totalLevel + o.volume)) {
		return false
	}
	if (o.rateZero & (1 << o.state)) == 0 {
		return false
	}
	return true
}

// Prepare prepares the operator's data
func (o *Operator) Prepare(chip *Chip) {
	o.clock, o.outputRate = chip.clock, chip.outputRate
	o.currentLevel = int(o.totalLevel) + int(chip.tremoloValue&o.tremoloMask)
	o.waveCurrent = o.waveAdd
	if phase := chip.vibratoPhase; phase&3 != 0 && o.vibStrength != 0 {
		depth := int(o.vibStrength >> (chip.vibratoStrength + (phase & 1)))
		if phase&4 != 0 {
			depth = -depth
		}

		o.waveCurrent += depth * int(o.freqMul) << ((o.chanData >> 10) & 7)
	}
}

// KeyOn updates the key-on state of the operator to true
func (o *Operator) KeyOn(mask uint8) {
	if o.keyOn == 0 {
		//Restart the frequency generator
		if cDBOPLWave > cWaveHandler {
			o.waveIndex = o.waveStart
		} else {
			o.waveIndex = 0
		}

		o.rateIndex = 0
		if o.reg60>>4 == 15 {
			o.volume = 0
			o.SetState(OperatorStateDecay)
		} else {
			o.SetState(OperatorStateAttack)
		}
	}
	o.keyOn |= mask
}

// KeyOff updates the key-on state of the operator to false
func (o *Operator) KeyOff(mask uint8) {
	o.keyOn &^= mask
	if o.keyOn == 0 {
		if o.state != OperatorStateOff {
			o.SetState(OperatorStateRelease)
		}
	}
}

// GetWave gets the current waveform of the operator
func (o *Operator) GetWave(index uint, vol int) int {
	switch cDBOPLWave {
	case cWaveHandler:
		return o.waveHandler(index, vol<<(3-cEnvExtra))
	case cWaveTableMul:
		wb := o.waveBase[index&uint(o.waveMask)]
		base := int(wb)
		mul := int(cMulTable[vol>>cEnvExtra])
		val := (base * mul) >> cMulSh
		return val
	case cWaveTableLog:
		wave := int32(o.waveBase[index&uint(o.waveMask)])
		total := uint32(int(wave&0x7fff) + vol<<(3-cEnvExtra))
		sig := int32(cExpTable[total&0xff])
		exp := total >> 8
		neg := int32(0)
		if wave < 0 {
			neg = -1
		}

		return int((sig^neg)-neg) >> exp
	default:
		panic("No valid wave routine")
	}
}

// GetSample gets the current waveform of the operator, as a sample
func (o *Operator) GetSample(modulation int) int {
	vol := o.ForwardVolume()
	if envSilent(int(vol)) {
		//Simply forward the wave
		o.waveIndex += o.waveCurrent
		return 0
	}

	index := o.ForwardWave()
	index = uint(int(index) + modulation)
	return o.GetWave(index, vol)
}
