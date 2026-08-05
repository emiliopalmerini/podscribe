package cli

import (
	"bytes"
	stdjson "encoding/json"
	"errors"
	"io"
	"reflect"
	"testing"

	sdk "github.com/emiliopalmerini/elevenlabs-go/elevenlabs"
)

func TestTranscriptJSONCodecMatchesStandardLibrary(t *testing.T) {
	invalidUTF8 := append([]byte(`{"text":"`), 0xff)
	invalidUTF8 = append(invalidUTF8, []byte(`","words":[]}`)...)
	tests := [][]byte{
		[]byte(preparedTranscriptJSON),
		[]byte(`{"text":"caffè 世界 <tag>","words":[{"text":"quoted\"word","type":"word","start":1.25,"end":1.5}],"unknown":{"z":2,"a":1}}`),
		[]byte(`{"text":"first","text":"last","words":[]}`),
		invalidUTF8,
	}

	for _, raw := range tests {
		var want sdk.Transcript
		if err := stdjson.Unmarshal(raw, &want); err != nil {
			t.Fatalf("encoding/json.Unmarshal(%q) error = %v", raw, err)
		}
		got, _, err := transcriptFromRaw(raw, "test")
		if err != nil {
			t.Fatalf("transcriptFromRaw(%q) error = %v", raw, err)
		}
		if !reflect.DeepEqual(*got, want) {
			t.Fatalf("transcriptFromRaw(%q) = %+v, want %+v", raw, *got, want)
		}

		gotJSON, err := transcriptJSON(got)
		if err != nil {
			t.Fatalf("transcriptJSON() error = %v", err)
		}
		wantJSON, err := stdjson.Marshal(&want)
		if err != nil {
			t.Fatalf("encoding/json.Marshal() error = %v", err)
		}
		if !bytes.Equal(gotJSON, wantJSON) {
			t.Fatalf("transcriptJSON() = %s, want %s", gotJSON, wantJSON)
		}
	}
}

func TestTranscriptJSONCodecRejectsInvalidInputLikeStandardLibrary(t *testing.T) {
	for _, raw := range [][]byte{
		[]byte(`{`),
		[]byte(`{"words":[{"start":"not-a-number"}]}`),
		[]byte(`{"text":"valid"} {"text":"second"}`),
	} {
		var standard sdk.Transcript
		decoder := stdjson.NewDecoder(bytes.NewReader(raw))
		standardErr := decoder.Decode(&standard)
		if standardErr == nil {
			var trailing any
			if err := decoder.Decode(&trailing); err != io.EOF {
				standardErr = err
				if err == nil {
					standardErr = errors.New("input contains a second JSON value")
				}
			}
		}
		_, _, gotErr := readTranscriptInput(bytes.NewReader(raw), nil)
		if (gotErr == nil) != (standardErr == nil) {
			t.Fatalf("readTranscriptInput(%q) error = %v, encoding/json error = %v", raw, gotErr, standardErr)
		}
	}
}
