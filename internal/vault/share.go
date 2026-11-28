package vault

import (
	"errors"
	"strings"
	"unicode/utf8"
)

const (
	MaxShareCipherBytes = 32 * 1024
	MinShareTTLSeconds  = 60
	MaxShareTTLSeconds  = 90 * 24 * 3600
	MaxShareViewsLimit  = 1000
	MinSharePasscodeLen = 4
	MaxSharePasscodeLen = 64
	MaxShareLabelRunes  = 80
)

type ShareCreateInput struct {
	Label            string `json:"label"`
	Ciphertext       string `json:"ciphertext"`
	ExpiresInSeconds int64  `json:"expiresInSeconds"`
	MaxViews         int64  `json:"maxViews"`
	Passcode         string `json:"passcode"`
	HasPassword      bool   `json:"hasPassword"`
	HasTotp          bool   `json:"hasTotp"`
	HasRecoveryCodes bool   `json:"hasRecoveryCodes"`
}

func (in *ShareCreateInput) Validate() error {
	in.Label = strings.TrimSpace(in.Label)
	if utf8.RuneCountInString(in.Label) > MaxShareLabelRunes {
		return errors.New("分享备注长度不能超过 80 个字符")
	}
	var err error
	if in.Ciphertext, err = checkBase64Range(in.Ciphertext, MinCipherBytes, MaxShareCipherBytes, "分享加密载荷"); err != nil {
		return err
	}
	if in.ExpiresInSeconds < MinShareTTLSeconds || in.ExpiresInSeconds > MaxShareTTLSeconds {
		return errors.New("分享有效期须在 1 分钟至 90 天之间")
	}
	if in.MaxViews < 0 || in.MaxViews > MaxShareViewsLimit {
		return errors.New("最大查看次数须在 0（不限）至 1000 次之间")
	}
	in.Passcode = strings.TrimSpace(in.Passcode)
	if in.Passcode != "" {
		n := utf8.RuneCountInString(in.Passcode)
		if n < MinSharePasscodeLen || n > MaxSharePasscodeLen {
			return errors.New("访问提取码长度须为 4–64 位")
		}
	}
	return nil
}
