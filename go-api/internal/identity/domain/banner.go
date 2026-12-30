package domain

type ExploreBanner struct {
	ID        string        `json:"id"`
	Content   BannerContent `json:"content"`
	Link      string        `json:"link"`
	Sort      int32         `json:"sort"`
	Status    string        `json:"status"`
	CreatedAt string        `json:"created_at"`
}
type BannerContent struct {
	Category    string `json:"category"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Image       string `json:"img-src"`
}
