package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenAIResponsesToolAccountError(t *testing.T) {
	cc := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Extra: map[string]any{"openai_responses_supported": false}}
	native := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Extra: map[string]any{"openai_responses_supported": true}}
	tools := []byte(`{"tools":[{"type":"function","name":"read_file","parameters":{"type":"object"}}]}`)
	require.NotNil(t, OpenAIResponsesToolAccountError(cc, "gpt-6.1-sol", tools))
	require.NotNil(t, OpenAIResponsesToolAccountError(cc, "gpt-6.1-terra", tools))
	require.Nil(t, OpenAIResponsesToolAccountError(native, "gpt-6.1-sol", tools))
	require.Nil(t, OpenAIResponsesToolAccountError(cc, "gpt-6.1-sol", []byte(`{"tools":[]}`)))
	require.Nil(t, OpenAIResponsesToolAccountError(cc, "gpt-5.6-terra", tools))
	alias := *cc
	alias.Credentials = map[string]any{"model_mapping": map[string]any{"my-model": "gpt-6.1-sol"}}
	require.NotNil(t, OpenAIResponsesToolAccountError(&alias, "my-model", tools))
	grok := &Account{Platform: PlatformGrok, Type: AccountTypeAPIKey}
	require.Nil(t, OpenAIResponsesToolAccountError(grok, "gpt-6.1-sol", tools))
}

func TestOpenAIResponsesToolAccountErrorRuntimeTools(t *testing.T) {
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Extra: map[string]any{"openai_responses_supported": false}}
	for _, body := range []string{
		`{"input":[{"type":"additional_tools","tools":[{"type":"function","name":"read_file","parameters":{"type":"object"}}]}]}`,
		`{"tools":[],"input":[{"type":"additional_tools","tools":[{"type":"function","name":"read_file","parameters":{"type":"object"}}]}]}`,
	} {
		require.NotNil(t, OpenAIResponsesToolAccountError(account, "gpt-6.1-sol", []byte(body)))
	}
}
