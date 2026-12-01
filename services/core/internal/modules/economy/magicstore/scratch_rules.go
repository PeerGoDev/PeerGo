package magicstore

import "errors"

const (
	ScratchStockCap = 120
	ScratchDailyCap = 20
)

var ErrScratchStockEmpty = errors.New("member has no scratch card to draw")

type ScratchRewardKind string

const (
	ScratchNone   ScratchRewardKind = "none"
	ScratchMagic  ScratchRewardKind = "magic"
	ScratchMakeup ScratchRewardKind = "makeup"
	ScratchName   ScratchRewardKind = "id"
	ScratchVIP    ScratchRewardKind = "vip"
	ScratchMedal  ScratchRewardKind = "medal"
)

type ScratchPackOption struct {
	Quantity int
	Gifted   int
}

func ScratchPackOptions() []ScratchPackOption {
	return []ScratchPackOption{{Quantity: 1}, {Quantity: 20, Gifted: 1}, {Quantity: 50, Gifted: 3}}
}

func scratchPackGift(quantity int) (int, bool) {
	for _, pack := range ScratchPackOptions() {
		if pack.Quantity == quantity {
			return pack.Gifted, true
		}
	}
	return 0, false
}

func validScratchRewards(game ScratchGame) bool {
	if !game.TicketMode {
		for _, prize := range game.Prizes {
			if prize.Kind != "" || prize.Days != 0 {
				return false
			}
		}
		return true
	}
	if game.DailyLimit > ScratchDailyCap {
		return false
	}
	var weight, nominal, medalWeight, medalValue int64
	var medalCount int
	for _, prize := range game.Prizes {
		weight += prize.Weight
		nominal += prize.Weight * prize.Payout
		switch prize.Kind {
		case ScratchNone:
			if prize.Payout != 0 || prize.Days != 0 {
				return false
			}
		case ScratchMagic, ScratchMakeup:
			if prize.Payout <= 0 || prize.Days != 0 {
				return false
			}
		case ScratchName:
			if prize.Payout <= 0 || (prize.Days != 1 && prize.Days != 7) {
				return false
			}
		case ScratchVIP:
			if prize.Payout <= 0 || prize.Days != 1 {
				return false
			}
		case ScratchMedal:
			if prize.Payout <= 0 || prize.Days != 0 {
				return false
			}
			medalCount++
			medalWeight, medalValue = prize.Weight, prize.Weight*prize.Payout
		default:
			return false
		}
	}
	// Check the largest discount both before and after removing an owned medal.
	return weight == 10_000 && medalCount <= 1 && medalWeight < weight &&
		nominal*53 <= game.Price*50*weight &&
		(nominal-medalValue)*53 <= game.Price*50*(weight-medalWeight)
}
