package coremon

import (
	"strings"

	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	authTx "github.com/cosmos/cosmos-sdk/x/auth/tx"

	ctypes "github.com/InjectiveLabs/sdk-go/chain/types"
	chainclient "github.com/InjectiveLabs/sdk-go/client/chain"
)

var (
	injectiveCdc codec.Codec
)

func init() {
	setAccountPrefixes("inj")
	chainCtx, _ := chainclient.NewClientContext("", "", nil)
	injectiveCdc = codec.NewProtoCodec(chainCtx.InterfaceRegistry)
}

const (
	Bech32MainPrefix          = "inj"
	InjectiveBondDenom        = "inj"
	InjectiveCoinType         = 60
	InjectiveSigningAlgorithm = "eth_secp256k1"
)

func setAccountPrefixes(accountAddressPrefix string) {
	// Set prefixes
	accountPubKeyPrefix := accountAddressPrefix + "pub"
	validatorAddressPrefix := accountAddressPrefix + "valoper"
	validatorPubKeyPrefix := accountAddressPrefix + "valoperpub"
	consNodeAddressPrefix := accountAddressPrefix + "valcons"
	consNodePubKeyPrefix := accountAddressPrefix + "valconspub"

	// Set and seal config
	config := sdk.GetConfig()
	config.SetBech32PrefixForAccount(accountAddressPrefix, accountPubKeyPrefix)
	config.SetBech32PrefixForValidator(validatorAddressPrefix, validatorPubKeyPrefix)
	config.SetBech32PrefixForConsensusNode(consNodeAddressPrefix, consNodePubKeyPrefix)

	ctypes.SetBech32Prefixes(config)
	ctypes.SetBip44CoinType(config)
}

func decodeABCITx(txbz []byte) (sdk.Tx, error) {
	parsedTx, err := authTx.DefaultTxDecoder(injectiveCdc)(txbz)
	if err == nil || !strings.Contains(err.Error(), "errUnknownField") {
		return parsedTx, err
	}

	// The chain may run newer protos than sdk-go (e.g. a new field in a nested msg type),
	// decode ignoring unknown fields instead of failing the whole block. TxRaw and Tx share
	// the wire format, so the raw bytes unmarshal into Tx directly.
	var protoTx txtypes.Tx
	if err := injectiveCdc.Unmarshal(txbz, &protoTx); err != nil {
		return nil, err
	}

	return authTx.WrapTx(&protoTx).GetTx(), nil
}
