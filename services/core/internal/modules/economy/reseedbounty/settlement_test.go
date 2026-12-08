package reseedbounty

import "testing"

func TestAmountsForMode(t *testing.T) {
	cases := []struct {
		name            string
		amount, fee     int64
		mode            string
		wantReserved    int64
		wantPayout      int64
	}{
		{"deduct holds only bounty", 1000, 80, FeeModeDeduct, 1000, 920},
		{"deduct zero fee", 1000, 0, FeeModeDeduct, 1000, 1000},
		{"extra holds bounty plus fee", 1000, 80, FeeModeExtra, 1080, 1000},
		{"extra zero fee", 1000, 0, FeeModeExtra, 1000, 1000},
		{"unknown mode keeps legacy behavior", 1000, 80, "legacy", 1080, 1000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reserved, payout := amountsForMode(tc.amount, tc.fee, tc.mode)
			if reserved != tc.wantReserved || payout != tc.wantPayout {
				t.Fatalf("amountsForMode(%d,%d,%q) = (%d,%d), want (%d,%d)",
					tc.amount, tc.fee, tc.mode, reserved, payout, tc.wantReserved, tc.wantPayout)
			}
			// 手续费在两种模式下都应从冻结额中平衡出去：
			// deduct: payout + fee == reserved；extra: payout + fee == reserved。
			if payout+tc.fee != reserved {
				t.Fatalf("postings do not balance: payout %d + fee %d != reserved %d", payout, tc.fee, reserved)
			}
		})
	}
}
