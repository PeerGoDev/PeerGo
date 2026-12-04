package httpserver

import (
	"errors"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
)

// Only return known field names and fixed hints. Validator errors can contain
// uploaded content or request headers, so neither their text nor values go in logs.
func torrentUploadContractFailure(err error) (field, detail string) {
	var requestErr *openapi3filter.RequestError
	var schemaErr *openapi3.SchemaError
	var parseErr *openapi3filter.ParseError
	switch {
	case errors.As(err, &requestErr) && requestErr.Parameter != nil:
		field = requestErr.Parameter.Name
	case errors.As(err, &schemaErr):
		if path := schemaErr.JSONPointer(); len(path) > 0 {
			field = path[0]
		}
	case errors.As(err, &parseErr):
		if path := parseErr.Path(); len(path) > 0 {
			field, _ = path[0].(string)
		}
	}
	switch field {
	case "X-CSRF-Token":
		return "csrf", "上传会话校验信息不完整，请保留表单内容并重新打开上传页后提交。"
	case "Idempotency-Key":
		return "idempotency_key", "上传请求编号无效，请保留表单内容并重新打开上传页后提交。"
	case "category_id":
		return field, "种子分类无效，请重新选择分类。"
	case "title":
		return field, "请填写种子标题，最多 240 个字符。"
	case "subtitle":
		return field, "种子副标题最多 300 个字符。"
	case "description":
		return field, "种子描述过长或格式无效，请检查描述。"
	case "media_info":
		return field, "MediaInfo 或 BDInfo 过长或格式无效，请检查该栏。"
	case "anonymous":
		return field, "匿名上传选项无效，请重新选择。"
	case "imdb_id", "tmdb_id", "douban_id":
		return field, "外部资料链接或编号无效，请检查 IMDb、TMDB 和豆瓣字段。"
	case "facet_selections":
		return field, "种子分类属性无效，请重新选择类型、地区、来源等选项。"
	case "screenshots":
		return field, "截图格式或数量不符合要求，请检查截图后重新选择。"
	case "torrent_file":
		return field, "种子文件部分不符合上传要求，请重新选择 .torrent 文件。"
	default:
		return "multipart", "上传表单格式不完整。请保留已填写的信息，重新打开上传页并选择种子和截图后提交。"
	}
}
