package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"vpk-manager/internal/platform/protocol"
)

// Only a validated digest may cross from library into an approved download.
// Keep layout, grouping and image metadata out of the authorization payload.
func (m *ServerSyncMap) UnmarshalJSON(data []byte) error {
	type wireMap ServerSyncMap
	var row struct {
		wireMap
		Library *SyncMapCard `json:"library"`
		Display *SyncMapCard `json:"display_library"`
	}
	if err := json.Unmarshal(data, &row); err != nil {
		return err
	}
	*m = ServerSyncMap(row.wireMap)
	if row.Library != nil {
		m.hasLibrary = true
		m.card = *row.Library
		m.card.DisplayOnly = false
		m.card.Artwork = ""
		// Local relations are for rendering only. Never let a second digest or
		// a display group replace an existing Workshop authorization.
		if d := row.Display; d != nil && m.card.Role == "single" && m.WorkshopID == "" {
			m.card.ThumbnailVersion = d.ThumbnailVersion
			if d.GroupID != "" && (d.Role == "main" && d.GroupID == m.ID || d.Role == "dependency" && d.GroupID != m.ID) {
				m.card.DisplayOnly = true
				m.card.GroupID, m.card.Role = d.GroupID, d.Role
				if d.Title != "" {
					m.card.Title = d.Title
				}
			}
		}
	}
	return nil
}

type SyncMapCard struct {
	Artwork          string   `json:"artwork,omitempty"`
	DisplayOnly      bool     `json:"display_only,omitempty"`
	ID               string   `json:"id"`
	GroupID          string   `json:"group_id"`
	Role             string   `json:"role"`
	Part             int      `json:"part"`
	PartTotal        int      `json:"part_total"`
	Workshop         string   `json:"workshop,omitempty"`
	Title            string   `json:"title,omitempty"`
	Author           string   `json:"author_name,omitempty"`
	Chapters         int      `json:"chapter_count,omitempty"`
	Campaigns        []string `json:"campaigns,omitempty"`
	PreviewURL       string   `json:"preview_url,omitempty"`
	ThumbnailVersion string   `json:"thumbnail_version,omitempty"`
	SHA256           string   `json:"sha256,omitempty"`
	Cover            string   `json:"cover,omitempty"`
	Thumbnail        string   `json:"thumbnail,omitempty"`
}

type SyncRemovedCard struct {
	Filename        string `json:"filename"`
	ID              string `json:"id"`
	GroupID         string `json:"group_id"`
	GroupTitle      string `json:"group_title"`
	GroupWorkshopID string `json:"group_workshop_id"`
	GroupSize       int    `json:"group_size"`
	Role            string `json:"role"`
	Part            int    `json:"part"`
	PartTotal       int    `json:"part_total"`
	Title           string `json:"title"`
}

// Join only after approval and queue exclusions. A historical group never
// supplies a filename, a cleanup identity, or a member of a download group.
func syncRemovedCards(cleanup []ServerSyncLocal, items []serverSyncDeleted) []SyncRemovedCard {
	var cards []SyncRemovedCard
	for _, file := range cleanup {
		var match *serverSyncDeleted
		for i := range items {
			r := &items[i]
			if r.Status != "removed" || r.HasErrors || !syncDeletionIdentity(file, r.ID, r.WorkshopID) {
				continue
			}
			if match != nil { // Ambiguous history: keep the original single row.
				match = nil
				break
			}
			match = r
		}
		var card SyncRemovedCard
		if match == nil || len(match.Library) == 0 || json.Unmarshal(match.Library, &card) != nil || card.GroupID == "" || match.ID == "" {
			continue
		}
		card.Filename, card.ID = file.Name, match.ID
		if !protocol.IsValidWorkshopID(card.GroupWorkshopID) {
			card.GroupWorkshopID = ""
		}
		cards = append(cards, card)
	}
	return cards
}

func (a *App) syncMapCards(server string, maps []ServerSyncMap) []SyncMapCard {
	cards := make([]SyncMapCard, 0, len(maps))
	preferred := a.GetWorkshopPreferredIP()
	for _, m := range maps {
		card := m.card
		card.ID, card.Workshop, card.Cover, card.Thumbnail = m.ID, "", "", ""
		if protocol.IsValidWorkshopID(m.WorkshopID) {
			card.Workshop = m.WorkshopID
		}
		if protocol.IsValidWorkshopID(m.ID) {
			card.Workshop = m.ID
		}
		if a.proxyServer != nil && card.PreviewURL != "" {
			card.Cover = a.proxyServer.WorkshopThumbnailURL(card.PreviewURL, preferred)
		}
		if m.ID != "" && m.ID != "." && m.ID != ".." {
			card.Thumbnail = "https://" + server + publicMapsPath + "/" + url.PathEscape(m.ID) + "/thumbnail"
			if card.ThumbnailVersion != "" {
				card.Thumbnail += "?v=" + url.QueryEscape(card.ThumbnailVersion)
			}
		}
		cards = append(cards, card)
	}
	a.mapArt.register(a.GetRootDirectory(), server, cards)
	return cards
}

const steamMapCoverEndpoint = "https://api.steampowered.com/ISteamRemoteStorage/GetPublishedFileDetails/v1/"

// A group is a display aid, not consent to discover more download targets.
// Apply the same exact IDs to both the preview and the refreshed plan.
func (a *App) DownloadServerMapGroup(planID, groupID string, ids []string, confirmed bool) (ServerMapSyncResult, error) {
	return a.startServerMapSync(planID, false, confirmed, func(p *serverMapSyncPlan) error {
		return p.selectMissingGroup(groupID, ids)
	})
}

func (p *serverMapSyncPlan) selectMissingGroup(groupID string, ids []string) error {
	invalid := errors.New("分组或待下载文件已改变，请重新检查地图")
	if groupID == "" || len(ids) < 2 || len(ids) > len(p.Missing) {
		return invalid
	}
	members := make(map[string]bool)
	seen := make(map[string]bool)
	for _, card := range p.MapCards {
		if card.DisplayOnly {
			continue
		}
		key := strings.ToLower(card.ID)
		if seen[key] {
			return invalid
		}
		seen[key] = true
		if card.GroupID == groupID && ((card.ID == groupID && card.Role == "main") || (card.ID != groupID && card.Role == "dependency")) {
			members[card.ID] = true
		}
	}
	if !members[groupID] {
		return invalid
	}
	selected := make([]ServerSyncMap, 0, len(ids))
	var size int64
	for _, id := range ids {
		one := *p
		if !members[id] || one.selectMissing(id) != nil {
			return invalid
		}
		delete(members, id)
		selected = append(selected, one.Missing[0])
		size += one.Bytes
	}
	p.Missing, p.Bytes = selected, size
	p.RequiresConfirmation = hasManualSyncDownloads(selected)
	p.Cleanup, p.Replacements = nil, nil
	return nil
}

func steamMapPreview(client *http.Client, id string) (string, error) {
	resp, err := client.PostForm(steamMapCoverEndpoint, url.Values{"itemcount": {"1"}, "publishedfileids[0]": {id}})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Steam 工坊返回 %d", resp.StatusCode)
	}
	var result struct {
		Response struct {
			Items []struct {
				ID      string `json:"publishedfileid"`
				Result  int    `json:"result"`
				Preview string `json:"preview_url"`
			} `json:"publishedfiledetails"`
		} `json:"response"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&result); err != nil {
		return "", err
	}
	items := result.Response.Items
	if len(items) != 1 || items[0].Result != 1 || items[0].ID != id || items[0].Preview == "" {
		return "", errWorkshopItemNotFound
	}
	return items[0].Preview, nil
}

// Covers are optional and fetched only for visible campaigns, not during sync.
func (a *App) GetSyncMapCover(id string) (string, error) {
	if !protocol.IsValidWorkshopID(id) {
		return "", errors.New("工坊 ID 无效")
	}
	if a.proxyServer == nil {
		return "", errors.New("工坊缩略图服务尚未就绪")
	}
	preferred := a.GetWorkshopPreferredIP()
	if cached := a.proxyServer.CachedWorkshopCover(id, preferred); cached != "" {
		return cached, nil
	}
	preview, err := steamMapPreview(&http.Client{Timeout: 8 * time.Second}, id)
	if err != nil {
		return "", err
	}
	cover := a.proxyServer.WorkshopThumbnailURL(preview, preferred)
	if cover == "" {
		return "", errors.New("工坊缩略图地址不可用")
	}
	a.proxyServer.RememberWorkshopCover(id, preview)
	return cover, nil
}
