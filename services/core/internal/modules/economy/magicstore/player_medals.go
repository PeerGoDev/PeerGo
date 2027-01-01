package magicstore

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// readPlayerMedals 读取骰宝榜单里出现的玩家所佩戴（或工作组）的勋章，
// 供前端在用户名后显示真实勋章图片。口径与「最新动态」一致：
//   - 仅展示勋章 definition.display_on_page
//   - 未过期（expires_at 为空或 > now）
//   - 非纪念章（state <> 'commemorative'）
//   - 工作组勋章(is_workgroup)或玩家正在佩戴(state='wearing')
//   - 必须有图片路径（image_small_path 优先，其次 image_large_path），无图不返回
//
// 只返回有勋章的玩家，按给定用户名顺序去重输出。
func readPlayerMedals(ctx context.Context, db pgx.Tx, usernames []string, now time.Time) ([]PlayerMedalEntry, error) {
	seen := make(map[string]struct{}, len(usernames))
	names := make([]string, 0, len(usernames))
	for _, name := range usernames {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	if len(names) == 0 {
		return []PlayerMedalEntry{}, nil
	}

	rows, err := db.Query(ctx, `
SELECT u.username,
       definition.name,
       COALESCE(definition.image_small_path, definition.image_large_path) AS image_path
FROM identity.users AS u
JOIN economy.user_medals AS holding ON holding.user_id = u.id
JOIN economy.medal_definitions AS definition ON definition.id = holding.medal_id
WHERE u.username = ANY($1)
  AND definition.display_on_page
  AND (holding.expires_at IS NULL OR holding.expires_at > $2)
  AND holding.state <> 'commemorative'
  AND (definition.is_workgroup OR holding.state = 'wearing')
  AND COALESCE(definition.image_small_path, definition.image_large_path) IS NOT NULL
  AND COALESCE(definition.image_small_path, definition.image_large_path) <> ''
ORDER BY u.username, holding.priority DESC, definition.priority DESC, definition.id`, names, now)
	if err != nil {
		return nil, fmt.Errorf("list player medals: %w", err)
	}
	defer rows.Close()

	byName := make(map[string][]PlayerMedal, len(names))
	for rows.Next() {
		var username, name, imagePath string
		if err := rows.Scan(&username, &name, &imagePath); err != nil {
			return nil, fmt.Errorf("scan player medal: %w", err)
		}
		if len(byName[username]) < 12 {
			byName[username] = append(byName[username], PlayerMedal{Name: name, ImagePath: imagePath})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("finish player medals: %w", err)
	}

	result := make([]PlayerMedalEntry, 0, len(names))
	for _, name := range names {
		medals := byName[name]
		if len(medals) == 0 {
			continue
		}
		result = append(result, PlayerMedalEntry{Username: name, Medals: medals})
		if len(result) == 50 {
			break
		}
	}
	return result, nil
}
