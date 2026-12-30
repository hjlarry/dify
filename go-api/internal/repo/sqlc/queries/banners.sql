-- name: ExploreBanners :many
SELECT id::text AS id, content, link, sort, status, created_at FROM exporle_banners
WHERE status='enabled'
  AND language=coalesce((SELECT b.language FROM exporle_banners AS b
      WHERE b.language=sqlc.arg(language)::text AND b.status='enabled' LIMIT 1),'en-US')
ORDER BY sort;
