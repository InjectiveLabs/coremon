package coremon

import (
	"encoding/base64"
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/gogoproto/proto"
)

// testnet (injective-888) tx at height 141746754, has permissions Namespace.evm_post_hook (field 9)
// unknown to the sdk-go in use.
const txWithUnknownField = "Cu0ECuUECjEvaW5qZWN0aXZlLnBlcm1pc3Npb25zLnYxYmV0YTEuTXNnQ3JlYXRlTmFtZXNwYWNlEq8ECippbmoxcnBwc3hxenJuYXNsNzc2a3VnN25kbnQ2bXJ1OHM4cWczd3l5Y3gSgAQKMGVyYzIwOjB4QWRDOTI0MURGRkZGM2JiMDVERUU0QTc5MjJCZmMzZTUzNUE4QUMyNRoMCghFVkVSWU9ORRgKGhQKC3BvbGljeUFkbWluEAEYgICAQBobChFjb250cmFjdEhvb2tBZG1pbhACGICAgIABGh4KFHJvbGVQZXJtaXNzaW9uc0FkbWluEAMYgICAgAIaGwoRcm9sZU1hbmFnZXJzQWRtaW4QBBiAgICABCJ1CippbmoxcnBwc3hxenJuYXNsNzc2a3VnN25kbnQ2bXJ1OHM4cWczd3l5Y3gSC3BvbGljeUFkbWluEhFjb250cmFjdEhvb2tBZG1pbhIUcm9sZVBlcm1pc3Npb25zQWRtaW4SEXJvbGVNYW5hZ2Vyc0FkbWluKn8KKmluajFycHBzeHF6cm5hc2w3NzZrdWc3bmRudDZtcnU4czhxZzN3eXljeBIIRVZFUllPTkUSC3BvbGljeUFkbWluEhFjb250cmFjdEhvb2tBZG1pbhIUcm9sZVBlcm1pc3Npb25zQWRtaW4SEXJvbGVNYW5hZ2Vyc0FkbWluQioweEFkQzkyNDFERkZGRjNiYjA1REVFNEE3OTIyQmZjM2U1MzVBOEFDMjVKKjB4QWRDOTI0MURGRkZGM2JiMDVERUU0QTc5MjJCZmMzZTUzNUE4QUMyNRj7xMtDEn0KXgpUCi0vaW5qZWN0aXZlLmNyeXB0by52MWJldGExLmV0aHNlY3AyNTZrMS5QdWJLZXkSIwohA6pEd/yAU0ZIZ4MlT8ZIkH+l5DuQVIHbbgc+WhS1CgTfEgQKAggBGFcSGwoVCgNpbmoSDjg4ODQzMjAwMDAwMDAwEIbyIRpAq7Rvwio6xH7hMGbAvbrigFX0ZW0Kt835KZfm1mM9KHUrffTl5W+SnRU/WUz2tLEbqnEATxts6vtPj9cdB1tnNg=="

func TestDecodeABCITxUnknownField(t *testing.T) {
	txbz, err := base64.StdEncoding.DecodeString(txWithUnknownField)
	if err != nil {
		t.Fatal(err)
	}

	parsedTx, err := decodeABCITx(txbz)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}

	msgs := parsedTx.GetMsgs()
	if len(msgs) == 0 {
		t.Fatal("no msgs decoded")
	}
	for _, msg := range msgs {
		t.Log(proto.MessageName(msg))
	}

	feeTx, ok := parsedTx.(sdk.FeeTx)
	if !ok {
		t.Fatalf("decoded tx %T is not a FeeTx", parsedTx)
	}
	if feeTx.GetGas() == 0 {
		t.Fatal("gas limit not decoded")
	}
}
