package magicstore

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"sort"
	"strconv"

	"github.com/google/uuid"
)

// SicboBetType is the kind of wager placed on a sicbo round.
type SicboBetType string

const (
	SicboBig      SicboBetType = "big"
	SicboSmall    SicboBetType = "small"
	SicboTriple   SicboBetType = "triple"
	SicboStraight SicboBetType = "straight"
	SicboNumber   SicboBetType = "number"
)

func validSicboBetType(betType SicboBetType) bool {
	switch betType {
	case SicboBig, SicboSmall, SicboTriple, SicboStraight, SicboNumber:
		return true
	default:
		return false
	}
}

// SicboDice is the sorted result of one draw (small <= middle <= large).
type SicboDice [3]int

// SicboAnalysis is the derived shape of a draw.
type SicboAnalysis struct {
	Sum        int
	Sorted     SicboDice
	IsTriple   bool
	IsStraight bool
	BigSmall   string // "big", "small" or "triple"
}

// AnalyzeSicbo classifies a three-dice draw. A triple beats every big/small
// bet (通杀). A straight is three consecutive values regardless of order.
func AnalyzeSicbo(dice SicboDice) SicboAnalysis {
	sorted := dice
	sort.Ints(sorted[:])
	isTriple := sorted[0] == sorted[1] && sorted[1] == sorted[2]
	isStraight := !isTriple && sorted[1] == sorted[0]+1 && sorted[2] == sorted[1]+1
	bigSmall := "small"
	if isTriple {
		bigSmall = "triple"
	} else if sorted[0]+sorted[1]+sorted[2] >= 11 {
		bigSmall = "big"
	}
	return SicboAnalysis{
		Sum: sorted[0] + sorted[1] + sorted[2], Sorted: sorted,
		IsTriple: isTriple, IsStraight: isStraight, BigSmall: bigSmall,
	}
}

// SicboOdds are the payout multipliers for a round, in basis points (1/10000).
// A value of 19500 means the winning payout is amount * 19500 / 10000.
type SicboOdds struct {
	BigSmallBPS       int64 `json:"big_small_bps"`
	TripleAnyBPS      int64 `json:"triple_any_bps"`
	StraightAnyBPS    int64 `json:"straight_any_bps"`
	NumberTripleBPS   int64 `json:"number_triple_bps"`
	NumberStraightBPS int64 `json:"number_straight_bps"`
	NumberOtherBPS    int64 `json:"number_other_bps"`
}

// SicboMultiplier returns the payout multiplier (bps) for a bet against a
// draw, or 0 when the bet loses. It is the exact server-side equivalent of the
// player-facing rules: big/small 1.95 with triples killing both, triple 5,
// straight 4, and a three-number pick paying 10/7/6 for triple/straight/other.
func SicboMultiplier(betType SicboBetType, betNumber string, analysis SicboAnalysis, odds SicboOdds) int64 {
	switch betType {
	case SicboBig:
		if !analysis.IsTriple && analysis.BigSmall == "big" {
			return odds.BigSmallBPS
		}
	case SicboSmall:
		if !analysis.IsTriple && analysis.BigSmall == "small" {
			return odds.BigSmallBPS
		}
	case SicboTriple:
		if analysis.IsTriple {
			return odds.TripleAnyBPS
		}
	case SicboStraight:
		if analysis.IsStraight {
			return odds.StraightAnyBPS
		}
	case SicboNumber:
		guess, valid := parseSicboNumbers(betNumber)
		if !valid || guess != analysis.Sorted {
			return 0
		}
		if analysis.IsTriple {
			return odds.NumberTripleBPS
		}
		if analysis.IsStraight {
			return odds.NumberStraightBPS
		}
		return odds.NumberOtherBPS
	}
	return 0
}

// parseSicboNumbers parses a three-digit pick like "123" into sorted dice.
func parseSicboNumbers(raw string) (SicboDice, bool) {
	if len(raw) != 3 {
		return SicboDice{}, false
	}
	var result SicboDice
	for index := 0; index < 3; index++ {
		value, err := strconv.Atoi(string(raw[index]))
		if err != nil || value < 1 || value > 6 {
			return SicboDice{}, false
		}
		result[index] = value
	}
	sort.Ints(result[:])
	return result, true
}

// DrawSicboDice derives three dice from a round seed using HMAC-SHA256. Each
// die uses a distinct counter and rejection sampling (limit multiple of 6) so
// every face is equally likely and anyone holding the revealed seed can
// reproduce the exact draw.
func DrawSicboDice(seed []byte, roundID uuid.UUID) SicboDice {
	var dice SicboDice
	for die := 0; die < 3; die++ {
		dice[die] = sicboUniformFace(seed, roundID, die)
	}
	return dice
}

func sicboUniformFace(seed []byte, roundID uuid.UUID, die int) int {
	limit := byte(256 - (256 % 6))
	for attempt := uint32(0); ; attempt++ {
		mac := hmac.New(sha256.New, seed)
		mac.Write(roundID[:])
		var counter [8]byte
		binary.BigEndian.PutUint32(counter[:4], uint32(die))
		binary.BigEndian.PutUint32(counter[4:], attempt)
		mac.Write(counter[:])
		value := mac.Sum(nil)[0]
		if value < limit {
			return int(value%6) + 1
		}
	}
}
