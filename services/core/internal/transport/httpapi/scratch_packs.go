package httpapi

import (
	"context"
	"net/http"
	"strconv"

	generated "github.com/peergo/peergo/services/core/internal/generated/api"
	"github.com/peergo/peergo/services/core/internal/modules/economy/magicstore"
)

func (h *Handler) BuyScratchPack(ctx context.Context, request generated.BuyScratchPackRequestObject) (generated.BuyScratchPackResponseObject, error) {
	if h.magicStore == nil {
		return nil, errMagicStoreUnavailable
	}
	var receipt magicstore.ScratchPackReceipt
	err := magicstore.ErrInput
	if request.Body != nil {
		receipt, err = h.magicStore.BuyScratchPack(ctx, sessionTokenFromContext(ctx), string(request.Params.XCSRFToken),
			request.Params.IdempotencyKey, int(request.Body.Quantity), request.Body.ExpectedVersion)
	}
	if err != nil {
		return magicResponse(ctx, err, func(p generated.Problem) (generated.BuyScratchPackResponseObject, bool) {
			switch p.Status {
			case http.StatusBadRequest:
				return generated.BuyScratchPack400ApplicationProblemPlusJSONResponse{ProblemResponseApplicationProblemPlusJSONResponse: problemEnvelope(p)}, true
			case http.StatusUnauthorized:
				return generated.BuyScratchPack401ApplicationProblemPlusJSONResponse(p), true
			case http.StatusForbidden:
				return generated.BuyScratchPack403ApplicationProblemPlusJSONResponse(p), true
			case http.StatusConflict:
				return generated.BuyScratchPack409ApplicationProblemPlusJSONResponse(p), true
			default:
				return nil, false
			}
		})
	}
	return generated.BuyScratchPack201JSONResponse{
		Id: receipt.ID, Quantity: generated.ScratchPackReceiptQuantity(receipt.Quantity), Gifted: receipt.Gifted,
		Stock: receipt.Stock, Cost: receipt.Cost, BalanceAfter: strconv.FormatInt(receipt.BalanceAfter, 10), Replayed: receipt.Replayed,
	}, nil
}
