package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	generated "github.com/peergo/peergo/services/core/internal/generated/api"
	"github.com/peergo/peergo/services/core/internal/modules/catalog"
)

func (h *Handler) ListZeroSeedTorrents(ctx context.Context, request generated.ListZeroSeedTorrentsRequestObject) (generated.ListZeroSeedTorrentsResponseObject, error) {
	params := request.Params
	page, err := h.catalog.ListZeroSeedTorrents(ctx, params.Limit, params.Offset, valueOrDefault(params.ExcludeNsfw, true), valueOrDefault(params.Sort, "oldest") == "largest")
	if errors.Is(err, catalog.ErrInvalidLimit) || errors.Is(err, catalog.ErrInvalidTorrentPage) {
		problem := newProblemFromContext(ctx, http.StatusBadRequest, "invalid_query", "请求参数无效", "请检查补种中心的分页参数。")
		return generated.ListZeroSeedTorrentsdefaultApplicationProblemPlusJSONResponse{Body: problem, StatusCode: http.StatusBadRequest}, nil
	}
	if err != nil {
		return nil, err
	}
	items := make([]generated.ZeroSeedTorrent, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, generated.ZeroSeedTorrent{
			TorrentId: item.TorrentID, Title: item.Title, Category: item.Category, Uploader: item.Uploader,
			SizeBytes: strconv.FormatInt(item.SizeBytes, 10), Seeders: 0, Leechers: item.Leechers, Completed: item.Completed,
			ZeroSince: item.ZeroSince, ObservedAt: item.ObservedAt,
		})
	}
	return generated.ListZeroSeedTorrents200JSONResponse{Items: items, Total: page.Total, Limit: page.Limit, Offset: page.Offset}, nil
}

func (h *Handler) ListOpenTorrentReseedRequests(ctx context.Context, request generated.ListOpenTorrentReseedRequestsRequestObject) (generated.ListOpenTorrentReseedRequestsResponseObject, error) {
	excludeNSFW := request.Params.ExcludeNsfw == nil || *request.Params.ExcludeNsfw
	page, err := h.catalog.ListOpenTorrentReseedRequests(ctx, request.Params.Limit, request.Params.Offset, excludeNSFW)
	if errors.Is(err, catalog.ErrInvalidLimit) || errors.Is(err, catalog.ErrInvalidTorrentPage) {
		problem := newProblemFromContext(ctx, http.StatusBadRequest, "invalid_query", "请求参数无效", "请检查补种中心的分页参数。")
		return generated.ListOpenTorrentReseedRequestsdefaultApplicationProblemPlusJSONResponse{
			Body: problem, StatusCode: http.StatusBadRequest,
		}, nil
	}
	if err != nil {
		return nil, err
	}
	items := make([]generated.OpenTorrentReseedRequest, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, generated.OpenTorrentReseedRequest{
			TorrentId: item.TorrentID, TorrentTitle: item.TorrentTitle, RequesterCount: item.RequesterCount,
			ReseedReward: reseedRewardOfferDTO(item.Reward),
		})
	}
	return generated.ListOpenTorrentReseedRequests200JSONResponse{
		Items: items, Total: page.Total, Limit: page.Limit, Offset: page.Offset,
	}, nil
}
