package jsondecode

import (
	"io"

	"github.com/bytedance/sonic/decoder"
)

const options = decoder.OptionCopyString | decoder.OptionValidateString

func Unmarshal(data []byte, value any) error {
	dec := decoder.NewDecoder(string(data))
	dec.SetOptions(options)
	if err := dec.Decode(value); err != nil {
		return err
	}
	return dec.CheckTrailings()
}

func NewDecoder(reader io.Reader) *decoder.StreamDecoder {
	dec := decoder.NewStreamDecoder(reader)
	dec.SetOptions(options)
	return dec
}
