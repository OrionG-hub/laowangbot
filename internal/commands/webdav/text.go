package webdav

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/OrionG-hub/laowangbot/internal/bot"
	"github.com/gotd/td/tg"
	"golang.org/x/text/unicode/norm"
)

// Link previews still represent text; unsupported media must not silently lose
// their attachment by falling back to a text-only archive.
func textMessageSupported(message *bot.Message) bool {
	if message.Text == "" {
		return false
	}
	media, ok := message.Raw.GetMedia()
	if !ok {
		return true
	}
	switch media.(type) {
	case *tg.MessageMediaEmpty, *tg.MessageMediaWebPage:
		return true
	default:
		return false
	}
}

type archivedMedia struct {
	File      string `json:"file"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	MessageID int    `json:"messageId,omitempty"`
	RecordID  int64  `json:"recordId,omitempty"`
}

type archivedMessage struct {
	AuthorID      string          `json:"authorId"`
	ID            int             `json:"id"`
	MediaTypes    []string        `json:"mediaTypes"`
	PeerID        string          `json:"peerId"`
	Text          string          `json:"text"`
	ThreadID      string          `json:"threadId,omitempty"`
	Timestamp     int             `json:"timestamp"`
	DateTime      string          `json:"datetime"`
	ReplyToID     int             `json:"replyToId,omitempty"`
	ReplyToPeerID string          `json:"replyToPeerId,omitempty"`
	MediaFile     string          `json:"mediaFile,omitempty"`
	MediaSize     int64           `json:"mediaSize,omitempty"`
	MediaSHA256   string          `json:"mediaSha256,omitempty"`
	GroupedID     string          `json:"groupedId,omitempty"`
	MediaFiles    []archivedMedia `json:"mediaFiles,omitempty"`
}

func mediaTypeOf(source *bot.MediaSource) string {
	if source == nil {
		return "document"
	}
	switch {
	case source.Photo:
		return "photo"
	case strings.HasPrefix(source.MimeType, "video/"):
		return "video"
	case strings.HasPrefix(source.MimeType, "audio/"):
		return "audio"
	default:
		return "document"
	}
}

func textArchiveFilename(message *bot.Message) string {
	ts := time.Unix(int64(message.Raw.Date), 0).In(time.FixedZone("Asia/Shanghai", 8*3600)).Format("150405")
	collapsed := strings.Join(strings.Fields(message.Text), " ")
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`/\:*?"<>|`, r) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return '_'
		}
		return r
	}, norm.NFC.String(collapsed))
	cleaned = strings.Trim(cleaned, "_. ")
	rs := []rune(cleaned)
	if len(rs) > 8 {
		cleaned = strings.Trim(string(rs[:8]), "_. ")
	}
	if cleaned == "" {
		return fmt.Sprintf("%s_%d.json", ts, message.ID)
	}
	return fmt.Sprintf("%s_%s_%d.json", ts, cleaned, message.ID)
}

func messageJSON(message *bot.Message, text string, mediaTypes []string, groupedID int64, media []archivedMedia) ([]byte, error) {
	if text == "" {
		text = message.Text
	}
	if mediaTypes == nil {
		mediaTypes = []string{}
	}
	record := archivedMessage{
		AuthorID:      bot.PeerID(message.Sender),
		ID:            message.ID,
		MediaTypes:    mediaTypes,
		PeerID:        message.ChatID,
		Text:          text,
		Timestamp:     message.Raw.Date,
		ReplyToID:     message.ReplyToID,
		ReplyToPeerID: bot.PeerID(message.ReplyToPeer),
	}
	record.DateTime = time.Unix(int64(message.Raw.Date), 0).In(time.FixedZone("Asia/Shanghai", 8*3600)).Format("2006-01-02 15:04:05")
	if message.TopicID > 0 {
		record.ThreadID = strconv.Itoa(message.TopicID)
	}
	if len(media) == 1 {
		record.MediaFile = media[0].File
		record.MediaSize = media[0].Size
		record.MediaSHA256 = media[0].SHA256
	} else if len(media) > 1 {
		record.MediaFiles = media
		if groupedID != 0 {
			record.GroupedID = strconv.FormatInt(groupedID, 10)
		}
	}
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
