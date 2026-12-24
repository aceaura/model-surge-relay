package chat

import (
	"bytes"
	"encoding/base64"
	"strings"

	"github.com/aceaura/model-surge-relay/backend/apperr"
)

const (
	maxChatAttachments     = 4
	maxChatAttachmentBytes = 4 << 20
	// 4 MiB encoded with standard padded base64 never exceeds this length.
	maxChatAttachmentBase64Len = 4 * ((maxChatAttachmentBytes + 2) / 3)
)

func normalizeAttachments(attachments []Attachment) []Attachment {
	if len(attachments) == 0 {
		return []Attachment{}
	}
	return append([]Attachment{}, attachments...)
}

func validateAttachments(content string, attachments []Attachment) error {
	if strings.TrimSpace(content) == "" && len(attachments) == 0 {
		return apperr.Field(apperr.InvalidRequest, "content", "content or attachments is required")
	}
	if len(attachments) > maxChatAttachments {
		return apperr.Field(apperr.InvalidRequest, "attachments", "at most 4 image attachments are allowed per message")
	}
	for _, attachment := range attachments {
		if !allowedAttachmentMIME(attachment.MIME) {
			return apperr.Field(apperr.InvalidRequest, "attachments", "attachment mime must be image/png, image/jpeg, image/webp or image/gif")
		}
		if attachment.Data == "" || strings.HasPrefix(attachment.Data, "data:") || len(attachment.Data) > maxChatAttachmentBase64Len {
			return apperr.Field(apperr.InvalidRequest, "attachments", "attachment data must be strict base64 without a data URL prefix")
		}
		decoded, err := base64.StdEncoding.Strict().DecodeString(attachment.Data)
		if err != nil || base64.StdEncoding.EncodeToString(decoded) != attachment.Data {
			return apperr.Field(apperr.InvalidRequest, "attachments", "attachment data must be strict base64 without a data URL prefix")
		}
		if len(decoded) == 0 || len(decoded) > maxChatAttachmentBytes {
			return apperr.Field(apperr.InvalidRequest, "attachments", "each attachment must not exceed 4 MiB when decoded")
		}
		if !attachmentMagicMatches(attachment.MIME, decoded) {
			return apperr.Field(apperr.InvalidRequest, "attachments", "attachment data does not match its declared mime")
		}
	}
	return nil
}

func allowedAttachmentMIME(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}

func attachmentMagicMatches(mime string, decoded []byte) bool {
	switch mime {
	case "image/png":
		return bytes.HasPrefix(decoded, []byte("\x89PNG\r\n\x1a\n"))
	case "image/jpeg":
		return bytes.HasPrefix(decoded, []byte{0xff, 0xd8, 0xff})
	case "image/gif":
		return bytes.HasPrefix(decoded, []byte("GIF87a")) || bytes.HasPrefix(decoded, []byte("GIF89a"))
	case "image/webp":
		return len(decoded) >= 12 && bytes.Equal(decoded[:4], []byte("RIFF")) && bytes.Equal(decoded[8:12], []byte("WEBP"))
	default:
		return false
	}
}
