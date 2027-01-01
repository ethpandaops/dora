package utils

import (
	"fmt"
	"html"
	"html/template"
	"math"
	"math/big"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethpandaops/dora/types"
	"github.com/prysmaticlabs/go-bitfield"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

func FormatETH(num string) string {
	floatNum, _ := strconv.ParseFloat(num, 64)
	return fmt.Sprintf("%.4f", floatNum/math.Pow10(18)) + " ETH"
}

func FormatETHFromGwei(gwei uint64) string {
	return fmt.Sprintf("%.4f", float64(gwei)/math.Pow10(9)) + " ETH"
}

func FormatETHFromGweiShort(gwei uint64) string {
	return fmt.Sprintf("%.4f", float64(gwei)/math.Pow10(9))
}

func FormatETHFromGweiP(gwei uint64, precision int) string {
	f := fmt.Sprintf("%%.%df ETH", precision)
	return fmt.Sprintf(f, float64(gwei)/math.Pow10(9))
}

func FormatFullEthFromGwei(gwei uint64) string {
	return fmt.Sprintf("%v ETH", uint64(float64(gwei)/math.Pow10(9)))
}

func FormatETHAddCommasFromGwei(gwei uint64) template.HTML {
	return FormatAddCommas(uint64(float64(gwei) / math.Pow10(9)))
}

// FormatEthWholeFromGwei formats a gwei amount as whole ETH with thousands separators, and with four decimals when it is not a whole number of ETH.
func FormatEthWholeFromGwei(gwei uint64) template.HTML {
	if gwei%1_000_000_000 != 0 {
		return template.HTML(FormatETHFromGwei(gwei))
	}

	return FormatAddCommas(gwei/1_000_000_000) + " ETH"
}

func FormatFloat(num float64, precision int) string {
	p := message.NewPrinter(language.English)
	f := fmt.Sprintf("%%.%vf", precision)
	s := strings.TrimRight(strings.TrimRight(p.Sprintf(f, num), "0"), ".")
	r := []rune(p.Sprintf(s, num))
	return string(r)
}

// FormatTokenAmount formats a token amount with intelligent decimal trimming
// (keeps significant digits for tiny values, thousands separators for large
// ones) so values stay readable in dense tables.
func FormatTokenAmount(amount float64, symbol string) string {
	var formatted string
	if amount == 0 {
		formatted = "0"
	} else {
		decimals := intelligentDecimals(amount)
		p := message.NewPrinter(language.English)
		s := p.Sprintf(fmt.Sprintf("%%.%df", decimals), amount)
		if decimals > 0 {
			s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
		}
		formatted = s
	}
	if symbol != "" {
		return formatted + " " + symbol
	}
	return formatted
}

// intelligentDecimals returns how many decimal places to keep for a value so
// that small values still show ~3 significant digits while normal values keep
// at most 6 decimals. Returns 0 for whole numbers.
func intelligentDecimals(value float64) int {
	if value == 0 {
		return 0
	}
	if value < 0 {
		value = -value
	}
	fullStr := fmt.Sprintf("%.18f", value)
	dotIdx := strings.Index(fullStr, ".")
	if dotIdx == -1 {
		return 0
	}
	decPart := fullStr[dotIdx+1:]
	firstNonZero := -1
	for i, c := range decPart {
		if c != '0' {
			firstNonZero = i
			break
		}
	}
	if firstNonZero == -1 {
		return 0
	}
	decimalsToKeep := 6
	if significantEnd := firstNonZero + 3; significantEnd > decimalsToKeep {
		decimalsToKeep = significantEnd
	}
	if decimalsToKeep > len(decPart) {
		decimalsToKeep = len(decPart)
	}
	return decimalsToKeep
}

func FormatBaseFee(weiValue uint64) template.HTML {
	// Convert wei to gwei (1 gwei = 1e9 wei)
	gweiValue := float64(weiValue) / 1e9

	// If less than 100,000 wei, show in wei
	if weiValue < 100000 {
		return template.HTML(string(FormatAddCommas(weiValue)) + " wei")
	}

	// If less than 100,000 gwei, show in gwei with 6 decimals, trimmed
	if gweiValue < 100000 {
		formatted := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.6f", gweiValue), "0"), ".")
		return template.HTML(formatted + " gwei")
	}

	// Show in ETH for very large values with 6 decimals, trimmed
	ethValue := gweiValue / 1e9
	formatted := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.6f", ethValue), "0"), ".")
	return template.HTML(formatted + " ETH")
}

func FormatBlobFeeDifference(eip7918Value, originalValue uint64) template.HTML {
	// Calculate the difference
	difference := eip7918Value - originalValue

	// Use the same formatting logic as FormatBaseFee for consistency
	return FormatBaseFee(difference)
}

func FormatTransactionValue(ethValue float64) template.HTML {
	// Convert ETH value to wei using big.Float to avoid uint64 overflow
	weiBigFloat := new(big.Float).SetFloat64(ethValue)
	weiBigFloat.Mul(weiBigFloat, new(big.Float).SetFloat64(1e18))

	// If less than 100,000 wei, show in wei
	if weiBigFloat.Cmp(new(big.Float).SetFloat64(100000)) < 0 {
		weiInt, _ := weiBigFloat.Int(nil)
		return template.HTML(string(FormatAddCommas(weiInt.Uint64())) + " wei")
	}

	// Convert to gwei
	gweiFloat, _ := new(big.Float).Quo(
		new(big.Float).Copy(weiBigFloat),
		new(big.Float).SetFloat64(1e9),
	).Float64()

	// If less than 100,000 gwei, show in gwei with 6 decimals, trimmed
	if gweiFloat < 100000 {
		formatted := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.6f", gweiFloat), "0"), ".")
		return template.HTML(formatted + " gwei")
	}

	// Show in ETH for large values with 6 decimals, trimmed
	formatted := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.6f", ethValue), "0"), ".")
	return template.HTML(formatted + " ETH")
}

// FormatTransactionFee formats a transaction fee in ETH with intelligent rounding.
// Cuts off decimals after 3 non-zero decimals, with min 6 decimals.
// Examples: 0.123456789 => 0.123456, 0.000023456244 => 0.0000234
// Does not include the unit (designed for table columns where space is limited).
func FormatTransactionFee(ethValue float64) template.HTML {
	formatted := formatWithIntelligentRounding(ethValue)
	return template.HTML(formatted)
}

// formatWithIntelligentRounding formats a float with intelligent rounding:
// - Minimum 6 decimal places
// - Cut off after 3 non-zero decimals (counting from first non-zero)
// Examples: 0.123456789 => 0.123456, 0.000023456244 => 0.0000234
func formatWithIntelligentRounding(value float64) string {
	if value == 0 {
		return "0"
	}

	// Format with high precision first
	fullStr := fmt.Sprintf("%.18f", value)

	// Find the decimal point
	dotIdx := strings.Index(fullStr, ".")
	if dotIdx == -1 {
		return strings.TrimRight(fullStr, "0")
	}

	intPart := fullStr[:dotIdx]
	decPart := fullStr[dotIdx+1:]

	// Find position of first non-zero digit in decimal part
	firstNonZero := -1
	for i, c := range decPart {
		if c != '0' {
			firstNonZero = i
			break
		}
	}

	// If no non-zero decimals, return integer part
	if firstNonZero == -1 {
		return intPart
	}

	// Calculate how many decimals to keep:
	// - At least 6 decimal places
	// - Or position of first non-zero + 3 significant digits
	minDecimals := 6
	significantEnd := firstNonZero + 3 // 3 significant digits after first non-zero

	decimalsToKeep := minDecimals
	if significantEnd > decimalsToKeep {
		decimalsToKeep = significantEnd
	}

	// Ensure we don't exceed available decimals
	if decimalsToKeep > len(decPart) {
		decimalsToKeep = len(decPart)
	}

	// Trim and format
	result := intPart + "." + decPart[:decimalsToKeep]
	result = strings.TrimRight(strings.TrimRight(result, "0"), ".")

	return result
}

func formatPercentageAlert(num float64, precision int, warnBelow float64, errBelow float64) template.HTML {
	p := message.NewPrinter(language.English)
	f := fmt.Sprintf("%%.%vf", precision)
	s := strings.TrimRight(strings.TrimRight(p.Sprintf(f, num), "0"), ".")
	r := []rune(p.Sprintf(s, num))
	switch {
	case num < errBelow:
		return template.HTML(fmt.Sprintf("<span class=\"text-danger\">%s%%</span>", string(r)))
	case num < warnBelow:
		return template.HTML(fmt.Sprintf("<span class=\"text-warning\">%s%%</span>", string(r)))
	default:
		return template.HTML(fmt.Sprintf("%s%%", string(r)))
	}
}

func FormatAddCommasFormatted(num float64, precision uint) template.HTML {
	p := message.NewPrinter(language.English)
	s := p.Sprintf(fmt.Sprintf("%%.%vf", precision), num)
	if precision > 0 {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return template.HTML(strings.ReplaceAll(string([]rune(p.Sprintf(s, num))), ",", `<span class="thousands-separator"></span>`))
}

func FormatBigNumberAddCommasFormatted(val hexutil.Big, precision uint) template.HTML {
	return FormatAddCommasFormatted(float64(val.ToInt().Int64()), 0)
}

func FormatAddCommas(n uint64) template.HTML {
	number := FormatFloat(float64(n), 2)

	number = strings.ReplaceAll(number, ",", `<span class="thousands-separator"></span>`)
	return template.HTML(number)
}

func FormatBitlist(b []byte, v []types.NamedValidator) template.HTML {
	p := bitfield.Bitlist(b)
	return formatBits(p.BytesNoTrim(), int(p.Len()), v)
}

func formatBits(b []byte, length int, v []types.NamedValidator) template.HTML {
	var buf strings.Builder
	buf.WriteString("<div class=\"text-bitfield text-monospace\">")
	perLine := 8
	for y := 0; y < len(b); y += perLine {
		start, end := y*8, (y+perLine)*8
		if end >= length {
			end = length
		}
		for x := start; x < end; x++ {
			if x%8 == 0 {
				if x != 0 {
					buf.WriteString("</span> ")
				}
				buf.WriteString("<span>")
			}
			if v != nil && x < len(v) {
				val := v[x]
				if val.Name != "" {
					buf.WriteString(fmt.Sprintf(`<span data-bs-toggle="tooltip" data-bs-placement="top" title="%v (%v)">`, val.Name, val.Index))
				} else {
					buf.WriteString(fmt.Sprintf(`<span data-bs-toggle="tooltip" data-bs-placement="top" title="%v">`, val.Index))
				}
			}
			bit := BitAtVector(b, x)
			if bit {
				buf.WriteString("1")
			} else {
				buf.WriteString("0")
			}
			if v != nil && x < len(v) {
				buf.WriteString("</span>")
			}
		}
		buf.WriteString("</span><br/>")
	}
	buf.WriteString("</div>")
	return template.HTML(buf.String())
}

func formatBitvectorValidators(bits []byte, validators []types.NamedValidator) template.HTML {
	invalidLen := false
	if len(bits)*8 != len(validators) {
		invalidLen = true
	}
	var buf strings.Builder
	buf.WriteString("<pre class=\"text-monospace\" style=\"font-size:1rem;\">")
	for i := 0; i < len(bits)*8; i++ {
		if invalidLen {
			if BitAtVector(bits, i) {
				buf.WriteString("1")
			} else {
				buf.WriteString("0")
			}
		} else {
			val := validators[i]
			if val.Name != "" {
				buf.WriteString(fmt.Sprintf(`<span data-bs-toggle="tooltip" data-bs-placement="top" title="%v (%v)">`, val.Name, val.Index))
			} else {
				buf.WriteString(fmt.Sprintf(`<span data-bs-toggle="tooltip" data-bs-placement="top" title="%v">`, val.Index))
			}
			if BitAtVector(bits, i) {
				buf.WriteString("1")
			} else {
				buf.WriteString("0")
			}
			buf.WriteString("</span>")
		}

		if (i+1)%64 == 0 {
			buf.WriteString("\n")
		} else if (i+1)%8 == 0 {
			buf.WriteString(" ")
		}
	}
	buf.WriteString("</pre>")
	return template.HTML(buf.String())
}

func FormatParticipation(v float64) template.HTML {
	return template.HTML(fmt.Sprintf("<span>%.2f %%</span>", v*100.0))
}

func FormatAmountFormatted(amount *big.Int, unit string, digits int, maxPreCommaDigitsBeforeTrim int, fullAmountTooltip bool, smallUnit bool, newLineForUnit bool) template.HTML {
	return formatAmount(amount, unit, digits, maxPreCommaDigitsBeforeTrim, fullAmountTooltip, smallUnit, newLineForUnit)
}
func FormatAmount(amount *big.Int, unit string, digits int) template.HTML {
	return formatAmount(amount, unit, digits, 0, true, false, false)
}
func FormatBigAmount(amount *hexutil.Big, unit string, digits int) template.HTML {
	return FormatAmount((*big.Int)(amount), unit, digits)
}
func FormatBytesAmount(amount []byte, unit string, digits int) template.HTML {
	return FormatAmount(new(big.Int).SetBytes(amount), unit, digits)
}
func formatAmount(amount *big.Int, unit string, digits int, maxPreCommaDigitsBeforeTrim int, fullAmountTooltip bool, smallUnit bool, newLineForUnit bool) template.HTML {
	// define display unit & digits used per unit max
	displayUnit := " " + unit
	var unitDigits int
	if unit == "ETH" || unit == "Ether" {
		unitDigits = 18
	} else if unit == "GWei" {
		unitDigits = 9
	} else {
		displayUnit = " ?"
		unitDigits = 0
	}

	// small unit & new line for unit handling
	{
		unit = displayUnit
		if newLineForUnit {
			displayUnit = "<BR />"
		} else {
			displayUnit = ""
		}
		if smallUnit {
			displayUnit += `<span style="font-size: .63rem;`
			if newLineForUnit {
				displayUnit += `color: grey;`
			}
			displayUnit += `">` + unit + `</span>`
		} else {
			displayUnit += unit
		}
	}

	trimmedAmount, fullAmount := trimAmount(amount, unitDigits, maxPreCommaDigitsBeforeTrim, digits, false)
	tooltip := ""
	if fullAmountTooltip {
		tooltip = fmt.Sprintf(` data-bs-toggle="tooltip" data-bs-placement="top" title="%s"`, fullAmount)
	}

	// done, convert to HTML & return
	return template.HTML(fmt.Sprintf("<span%s>%s%s</span>", tooltip, trimmedAmount, displayUnit))
}

func trimAmount(amount *big.Int, unitDigits int, maxPreCommaDigitsBeforeTrim int, digits int, addPositiveSign bool) (trimmedAmount, fullAmount string) {
	// Initialize trimmedAmount and postComma variables to "0"
	trimmedAmount = "0"
	postComma := "0"
	proceed := ""

	if amount != nil {
		s := amount.String()
		if amount.Sign() > 0 && addPositiveSign {
			proceed = "+"
		} else if amount.Sign() < 0 {
			proceed = "-"
			s = strings.Replace(s, "-", "", 1)
		}
		l := len(s)

		// Check if there is a part of the amount before the decimal point
		if l > int(unitDigits) {
			// Calculate length of preComma part
			l -= unitDigits
			// Set preComma to part of the string before the decimal point
			trimmedAmount = s[:l]
			// Set postComma to part of the string after the decimal point, after removing trailing zeros
			postComma = strings.TrimRight(s[l:], "0")

			// Check if the preComma part exceeds the maximum number of digits before the decimal point
			if maxPreCommaDigitsBeforeTrim > 0 && l > maxPreCommaDigitsBeforeTrim {
				// Reduce the number of digits after the decimal point by the excess number of digits in the preComma part
				l -= maxPreCommaDigitsBeforeTrim
				if digits < l {
					digits = 0
				} else {
					digits -= l
				}
			}
			// Check if there is only a part of the amount after the decimal point, and no leading zeros need to be added
		} else if l == unitDigits {
			// Set postComma to part of the string after the decimal point, after removing trailing zeros
			postComma = strings.TrimRight(s, "0")
			// Check if there is only a part of the amount after the decimal point, and leading zeros need to be added
		} else if l != 0 {
			// Use fmt package to add leading zeros to the string
			d := fmt.Sprintf("%%0%dd", unitDigits-l)
			// Set postComma to resulting string, after removing trailing zeros
			postComma = strings.TrimRight(fmt.Sprintf(d, 0)+s, "0")
		}

		fullAmount = trimmedAmount
		if len(postComma) > 0 {
			fullAmount += "." + postComma
		}

		// limit floating part
		if len(postComma) > digits {
			postComma = postComma[:digits]
		}

		// set floating point
		if len(postComma) > 0 {
			trimmedAmount += "." + postComma
		}
	}
	return proceed + trimmedAmount, proceed + fullAmount
}

func FormatEthBlockLink(blockNum uint64) template.HTML {
	caption := FormatAddCommas(blockNum)
	// Use local link when execution indexer is enabled
	if Config.ExecutionIndexer.Enabled {
		return template.HTML(fmt.Sprintf(`<a href="/block/%d">%v</a>`, blockNum, caption))
	}
	// Fall back to external explorer link
	if Config.Frontend.EthExplorerLink != "" {
		link, err := url.JoinPath(Config.Frontend.EthExplorerLink, "block", strconv.FormatUint(blockNum, 10))
		if err == nil {
			return template.HTML(fmt.Sprintf(`<a href="%v">%v</a>`, link, caption))
		}
	}
	return caption
}

func FormatEthBlockHashLink(blockHash []byte) template.HTML {
	caption := fmt.Sprintf("0x%x", blockHash)
	// Use local link when execution indexer is enabled
	if Config.ExecutionIndexer.Enabled {
		return template.HTML(fmt.Sprintf(`<a href="/block/%s">%s</a>`, caption, caption))
	}
	// Fall back to external explorer link
	if Config.Frontend.EthExplorerLink != "" {
		link, err := url.JoinPath(Config.Frontend.EthExplorerLink, "block", caption)
		if err == nil {
			return template.HTML(fmt.Sprintf(`<a href="%v">%v</a>`, link, caption))
		}
	}
	return template.HTML(caption)
}

// ensAddrHook returns the class + data-address attributes used by the client-side ENS
// name swap (static/js/explorer.js). The address is emitted lowercased so JS lookups
// against the page's ENS map are case-insensitive; href/clipboard stay raw hex.
func ensAddrHook(fullAddr string) string {
	return fmt.Sprintf(`class="ens-addr" data-address="%s"`, strings.ToLower(fullAddr))
}

// FormatEthAddressLinkBase returns the href prefix that client-side rendered
// address links put in front of the 0x-address so they point where
// FormatEthAddressLink links to. Empty when addresses are not linked at all.
func FormatEthAddressLinkBase() string {
	if Config.ExecutionIndexer.Enabled {
		return "/address/"
	}

	if Config.Frontend.EthExplorerLink != "" {
		link, err := url.JoinPath(Config.Frontend.EthExplorerLink, "address")
		if err == nil {
			return link + "/"
		}
	}

	return ""
}

// FormatEthTransactionLinkBase returns the href prefix that client-side rendered
// transaction links put in front of the 0x-hash so they point where
// FormatEthTransactionLink links to. Empty when transactions are not linked at all.
func FormatEthTransactionLinkBase() string {
	if Config.ExecutionIndexer.Enabled {
		return "/tx/"
	}

	if Config.Frontend.EthExplorerLink != "" {
		link, err := url.JoinPath(Config.Frontend.EthExplorerLink, "tx")
		if err == nil {
			return link + "/"
		}
	}

	return ""
}

func FormatEthAddressLink(address []byte) template.HTML {
	if len(address) == 0 {
		return template.HTML("")
	}

	fullAddr := common.BytesToAddress(address).Hex()
	// Short format: 4 bytes on each side (0x + 8 chars + … + 8 chars)
	shortAddr := fullAddr[:10] + "…" + fullAddr[len(fullAddr)-8:]

	// Use local link when execution indexer is enabled
	if Config.ExecutionIndexer.Enabled {
		return template.HTML(fmt.Sprintf(`<a %s href="/address/%s" data-bs-toggle="tooltip" title="%s">%s</a>`,
			ensAddrHook(fullAddr), fullAddr, fullAddr, shortAddr))
	}

	// Fall back to external explorer link
	if Config.Frontend.EthExplorerLink != "" {
		link, err := url.JoinPath(Config.Frontend.EthExplorerLink, "address", fullAddr)
		if err == nil {
			return template.HTML(fmt.Sprintf(`<a %s href="%v" data-bs-toggle="tooltip" title="%s">%v</a>`,
				ensAddrHook(fullAddr), link, fullAddr, shortAddr))
		}
	}

	return template.HTML(fmt.Sprintf(`<span %s data-bs-toggle="tooltip" title="%s">%s</span>`, ensAddrHook(fullAddr), fullAddr, shortAddr))
}

func FormatEthTransactionLink(hash []byte, width uint64) template.HTML {
	if len(hash) == 0 {
		return template.HTML("")
	}

	txhash := common.Hash(hash).String()
	caption := txhash
	if width > 0 && len(txhash) > int(width)+1 {
		caption = txhash[:width] + "…"
	}

	// Use local link when execution indexer is enabled
	if Config.ExecutionIndexer.Enabled {
		return template.HTML(fmt.Sprintf(`<a href="/tx/%s" data-bs-toggle="tooltip" title="%s">%s</a>`,
			txhash, txhash, caption))
	}

	// Fall back to external explorer link
	if Config.Frontend.EthExplorerLink != "" {
		link, err := url.JoinPath(Config.Frontend.EthExplorerLink, "tx", txhash)
		if err == nil {
			return template.HTML(fmt.Sprintf(`<a href="%v" data-bs-toggle="tooltip" title="%s">%v</a>`,
				link, txhash, caption))
		}
	}

	return template.HTML(fmt.Sprintf(`<span data-bs-toggle="tooltip" title="%s">%s</span>`, txhash, caption))
}

// ParsePubKeyFilter decodes a hex public key filter. A complete 40-byte XMSS key is
// returned in the 48-byte form keys are stored in.
func ParsePubKeyFilter(value string) []byte {
	keyBytes := common.FromHex(value)
	if key, ok := types.PubKeyFromBytes(keyBytes); ok {
		return key.Bytes()
	}

	return keyBytes
}

// FormatPubKey returns a public key as hex in its own length: 40 bytes for XMSS, 48 for BLS.
func FormatPubKey(pubkey []byte) string {
	if key, ok := types.PubKeyFromBytes(pubkey); ok {
		return fmt.Sprintf("%x", key.Native())
	}

	return fmt.Sprintf("%x", pubkey)
}

func FormatEthAddress(address []byte) template.HTML {
	caption := common.BytesToAddress(address).String()
	return template.HTML(caption)
}

// FormatEthAddressShort formats an Ethereum address in short form: 0xcBA360df…60ebC2d32
// The bytes parameter specifies how many bytes (hex char pairs) to show on each side (default 4)
func FormatEthAddressShort(address []byte, byteCount ...int) template.HTML {
	if len(address) == 0 {
		return template.HTML("")
	}

	fullAddr := common.BytesToAddress(address).Hex()
	showBytes := 4 // default: 4 bytes = 8 hex chars
	if len(byteCount) > 0 && byteCount[0] > 0 {
		showBytes = byteCount[0]
	}

	// Hex chars to show on each side (2 hex chars per byte)
	hexChars := showBytes * 2

	// fullAddr is like "0x1234567890abcdef1234567890abcdef12345678" (42 chars)
	// We want "0x" + first hexChars + "…" + last hexChars
	if len(fullAddr) <= 2+hexChars*2+1 {
		return template.HTML(template.HTMLEscapeString(fullAddr))
	}

	return template.HTML(template.HTMLEscapeString(fullAddr[:2+hexChars]) + "…" + template.HTMLEscapeString(fullAddr[len(fullAddr)-hexChars:]))
}

// FormatEthAddressShortLink formats an Ethereum address as a short link with optional contract icon
// isContract: whether to show the contract icon prefix
// byteCount: how many bytes (hex char pairs) to show on each side (default 4)
func FormatEthAddressShortLink(address []byte, isContract bool, byteCount ...int) template.HTML {
	if len(address) == 0 {
		return template.HTML(`<span class="text-muted">-</span>`)
	}

	fullAddr := common.BytesToAddress(address).Hex()
	showBytes := 4 // default: 4 bytes = 8 hex chars
	if len(byteCount) > 0 && byteCount[0] > 0 {
		showBytes = byteCount[0]
	}

	// Format the short address
	hexChars := showBytes * 2
	shortAddr := fullAddr
	if len(fullAddr) > 2+hexChars*2+1 {
		shortAddr = fullAddr[:2+hexChars] + "…" + fullAddr[len(fullAddr)-hexChars:]
	}

	// Build the HTML
	var result string
	if isContract {
		result = `<i class="fas fa-file-contract text-muted" style="font-size:0.8rem;margin-right:0.2rem" data-bs-toggle="tooltip" title="Contract"></i>`
	}

	// Use local link when execution indexer is enabled
	if Config.ExecutionIndexer.Enabled {
		result += fmt.Sprintf(`<a %s href="/address/%s" data-bs-toggle="tooltip" title="%s">%s</a>`,
			ensAddrHook(fullAddr), fullAddr, fullAddr, shortAddr)
	} else if Config.Frontend.EthExplorerLink != "" {
		// Fall back to external explorer link
		link, err := url.JoinPath(Config.Frontend.EthExplorerLink, "address", fullAddr)
		if err == nil {
			result += fmt.Sprintf(`<a %s href="%v" data-bs-toggle="tooltip" title="%s">%v</a>`,
				ensAddrHook(fullAddr), link, fullAddr, shortAddr)
		} else {
			result += fmt.Sprintf(`<span %s data-bs-toggle="tooltip" title="%s">%s</span>`, ensAddrHook(fullAddr), fullAddr, shortAddr)
		}
	} else {
		// No link available
		result += fmt.Sprintf(`<span %s data-bs-toggle="tooltip" title="%s">%s</span>`, ensAddrHook(fullAddr), fullAddr, shortAddr)
	}

	return template.HTML(result)
}

// FormatHexBytes formats a byte slice as a 0x-prefixed hex string
func FormatHexBytes(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	return fmt.Sprintf("0x%x", data)
}

// FormatWeiAmount formats a wei amount (passed as a base-10 string) into
// wei/gwei/ETH depending on magnitude, keeping precision (no float rounding).
//
// Heuristics mirror FormatBaseFee:
// - < 100000 wei -> show in wei
// - < 100000 gwei -> show in gwei (6 decimals, trimmed)
// - otherwise -> show in ETH (6 decimals, trimmed)
func FormatWeiAmount(weiStr string) template.HTML {
	weiStr = strings.TrimSpace(weiStr)
	if weiStr == "" {
		return template.HTML("0 wei")
	}

	wei := new(big.Int)
	if _, ok := wei.SetString(weiStr, 10); !ok {
		return template.HTML(template.HTMLEscapeString(weiStr))
	}

	// < 100000 wei
	if wei.Cmp(big.NewInt(100000)) < 0 {
		return template.HTML(template.HTMLEscapeString(wei.String()) + " wei")
	}

	// gwei = wei / 1e9
	gweiDen := big.NewInt(1_000_000_000)
	gweiRat := new(big.Rat).SetFrac(wei, gweiDen)
	// < 100000 gwei
	if gweiRat.Cmp(new(big.Rat).SetInt64(100000)) < 0 {
		s := gweiRat.FloatString(6)
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
		return template.HTML(template.HTMLEscapeString(s) + " gwei")
	}

	// eth = wei / 1e18
	ethDen := new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)
	ethRat := new(big.Rat).SetFrac(wei, ethDen)
	s := ethRat.FloatString(6)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	return template.HTML(template.HTMLEscapeString(s) + " ETH")
}

// FormatWeiDeltaAmount formats a signed wei delta (base-10 string) into
// wei/gwei/ETH with a + or - prefix (no float rounding).
func FormatWeiDeltaAmount(diffWeiStr string) template.HTML {
	diffWeiStr = strings.TrimSpace(diffWeiStr)
	if diffWeiStr == "" {
		return template.HTML("0 wei")
	}

	diff := new(big.Int)
	if _, ok := diff.SetString(diffWeiStr, 10); !ok {
		return template.HTML(template.HTMLEscapeString(diffWeiStr))
	}

	if diff.Sign() == 0 {
		return template.HTML("0 wei")
	}

	sign := "+"
	if diff.Sign() < 0 {
		sign = "-"
	}

	abs := new(big.Int).Abs(diff)

	// reuse the same unit heuristics as FormatWeiAmount
	if abs.Cmp(big.NewInt(100000)) < 0 {
		return template.HTML(sign + template.HTMLEscapeString(abs.String()) + " wei")
	}

	gweiDen := big.NewInt(1_000_000_000)
	gweiRat := new(big.Rat).SetFrac(abs, gweiDen)
	if gweiRat.Cmp(new(big.Rat).SetInt64(100000)) < 0 {
		s := gweiRat.FloatString(6)
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
		return template.HTML(sign + template.HTMLEscapeString(s) + " gwei")
	}

	ethDen := new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)
	ethRat := new(big.Rat).SetFrac(abs, ethDen)
	s := ethRat.FloatString(6)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	return template.HTML(sign + template.HTMLEscapeString(s) + " ETH")
}

// FormatHexBytesShort formats bytes as a 0x-prefixed hex string truncated in the middle:
// e.g. 0x1234abcd…c0ffee. The bytes parameter specifies how many bytes (hex pairs)
// to show on each side (default 4).
func FormatHexBytesShort(data []byte, byteCount ...int) template.HTML {
	if len(data) == 0 {
		return template.HTML(`<span class="text-muted">-</span>`)
	}

	full := FormatHexBytes(data)
	showBytes := 4
	if len(byteCount) > 0 && byteCount[0] > 0 {
		showBytes = byteCount[0]
	}
	hexChars := showBytes * 2

	// full is like "0x..." with 2+2*len(data) chars
	if len(full) <= 2+hexChars*2+1 {
		return template.HTML(fmt.Sprintf(`<span data-bs-toggle="tooltip" title="%s">%s</span>`,
			template.HTMLEscapeString(full), template.HTMLEscapeString(full)))
	}

	short := full[:2+hexChars] + "…" + full[len(full)-hexChars:]
	return template.HTML(fmt.Sprintf(`<span data-bs-toggle="tooltip" title="%s">%s</span>`,
		template.HTMLEscapeString(full), template.HTMLEscapeString(short)))
}

// FormatNFTTokenID formats a byte slice as a decimal NFT token ID
func FormatNFTTokenID(data []byte) string {
	if len(data) == 0 {
		return "0"
	}
	tokenID := new(big.Int).SetBytes(data)
	return tokenID.String()
}

// FormatEthAddressFull returns the full 0x-prefixed Ethereum address from bytes
func FormatEthAddressFull(address []byte) string {
	if len(address) == 0 {
		return ""
	}
	return common.BytesToAddress(address).Hex()
}

// FormatEthAddressFullLink returns the full Ethereum address with a link
func FormatEthAddressFullLink(address []byte) template.HTML {
	if len(address) == 0 {
		return template.HTML("")
	}

	fullAddr := common.BytesToAddress(address).Hex()

	// Use local link when execution indexer is enabled
	if Config.ExecutionIndexer.Enabled {
		return template.HTML(fmt.Sprintf(`<a %s href="/address/%s">%s</a>`, ensAddrHook(fullAddr), fullAddr, fullAddr))
	}

	// Fall back to external explorer link
	if Config.Frontend.EthExplorerLink != "" {
		link, err := url.JoinPath(Config.Frontend.EthExplorerLink, "address", fullAddr)
		if err == nil {
			return template.HTML(fmt.Sprintf(`<a %s href="%v">%v</a>`, ensAddrHook(fullAddr), link, fullAddr))
		}
	}

	return template.HTML(fullAddr)
}

// FormatEthHashShort formats an Ethereum hash (tx hash, block hash) in short form
func FormatEthHashShort(hash []byte, byteCount ...int) template.HTML {
	if len(hash) == 0 {
		return template.HTML("")
	}

	fullHash := fmt.Sprintf("0x%x", hash)
	showBytes := 6 // default: 6 bytes = 12 hex chars for hashes
	if len(byteCount) > 0 && byteCount[0] > 0 {
		showBytes = byteCount[0]
	}

	hexChars := showBytes * 2
	if len(fullHash) <= 2+hexChars*2+1 {
		return template.HTML(template.HTMLEscapeString(fullHash))
	}

	return template.HTML(template.HTMLEscapeString(fullHash[:2+hexChars]) + "…" + template.HTMLEscapeString(fullHash[len(fullHash)-hexChars:]))
}

// FormatContractCreationLink formats a link for a contract creation transaction
// Shows "New Contract" badge linking to the created contract address
func FormatContractCreationLink(fromAddr []byte, nonce uint64) template.HTML {
	createdAddr := crypto.CreateAddress(common.BytesToAddress(fromAddr), nonce)
	fullAddr := createdAddr.Hex()
	shortAddr := fullAddr[:2+8] + "…" + fullAddr[len(fullAddr)-8:]

	icon := `<i class="fas fa-plus-circle text-success" style="font-size:0.8rem;margin-right:0.2rem" data-bs-toggle="tooltip" title="Contract Creation"></i>`

	// Use local link when execution indexer is enabled
	if Config.ExecutionIndexer.Enabled {
		return template.HTML(fmt.Sprintf(`%s<a %s href="/address/%s" data-bs-toggle="tooltip" title="%s">%s</a>`,
			icon, ensAddrHook(fullAddr), fullAddr, fullAddr, shortAddr))
	}

	// Fall back to external explorer link
	if Config.Frontend.EthExplorerLink != "" {
		link, err := url.JoinPath(Config.Frontend.EthExplorerLink, "address", fullAddr)
		if err == nil {
			return template.HTML(fmt.Sprintf(`%s<a %s href="%v" data-bs-toggle="tooltip" title="%s">%v</a>`,
				icon, ensAddrHook(fullAddr), link, fullAddr, shortAddr))
		}
	}

	// No link available
	return template.HTML(fmt.Sprintf(`%s<span %s data-bs-toggle="tooltip" title="%s">%s</span>`,
		icon, ensAddrHook(fullAddr), fullAddr, shortAddr))
}

func FormatValidator(index uint64, name string) template.HTML {
	return formatValidator(index, name, "fa-male mr-2", false)
}

func FormatValidatorWithIndex(index uint64, name string) template.HTML {
	return formatValidator(index, name, "fa-male mr-2", true)
}

func FormatSlashedValidator(index uint64, name string) template.HTML {
	return formatValidator(index, name, "fa-user-slash mr-2 text-danger", true)
}

func formatValidator(index uint64, name string, icon string, withIndex bool) template.HTML {
	if index == math.MaxInt64 {
		return template.HTML(fmt.Sprintf("<span class=\"validator-label validator-index\"><i class=\"fas %v\"></i> unknown</span>", icon))
	} else if name != "" {
		var nameLabel string
		if withIndex {
			nameLabel = fmt.Sprintf("%v (%v)", html.EscapeString(name), index)
		} else {
			nameLabel = html.EscapeString(name)
		}
		return template.HTML(fmt.Sprintf("<span class=\"validator-label validator-name\" data-bs-toggle=\"tooltip\" data-bs-placement=\"top\" data-bs-title=\"%v\"><i class=\"fas %v\"></i> <a href=\"/validator/%v\">%v</a></span>", index, icon, index, nameLabel))
	}
	return template.HTML(fmt.Sprintf("<span class=\"validator-label validator-index\"><i class=\"fas %v\"></i> <a href=\"/validator/%v\">%v</a></span>", icon, index, index))
}

// FormatProposerWithBuildSource renders a proposer label whose leading icon
// reflects the payload build source on Gloas+ blocks: a house for self-built
// payloads and a hard-hat (linking to the builder) for builder-built payloads.
// Pre-Gloas blocks (hasBuilder == false) fall back to the default validator icon.
//
// Scheduled/missing slots (status == 0) and unknown proposers have no
// determinable build source and are rendered without any leading icon.
func FormatProposerWithBuildSource(status uint8, index uint64, name string, hasBuilder bool, builderIndex uint64, builderName string) template.HTML {
	if status == 0 || index == math.MaxInt64 {
		if index == math.MaxInt64 {
			return template.HTML(`<span class="validator-label validator-index">unknown</span>`)
		}
		if name != "" {
			return template.HTML(fmt.Sprintf(`<span class="validator-label validator-name"><a href="/validator/%v">%v</a></span>`, index, html.EscapeString(name)))
		}
		return template.HTML(fmt.Sprintf(`<span class="validator-label validator-index"><a href="/validator/%v">%v</a></span>`, index, index))
	}

	if !hasBuilder {
		return FormatValidator(index, name)
	}

	var iconHTML string
	if builderIndex == math.MaxUint64 {
		// self-built payload
		iconHTML = `<i class="fas fa-house mr-2" data-bs-toggle="tooltip" data-bs-placement="top" data-bs-title="Self-built payload"></i>`
	} else {
		// builder-built payload - the icon links to the builder details page and
		// names the builder in the tooltip when the buildoor inventory knows it
		iconHTML = fmt.Sprintf(`<a href="/builder/%v" class="builder-source-link" data-bs-toggle="tooltip" data-bs-placement="top" data-bs-title="Builder-built payload by %v"><i class="fas fa-hard-hat mr-2"></i></a>`, builderIndex, html.EscapeString(builderTooltipLabel(builderIndex, builderName)))
	}

	nameLabel := fmt.Sprintf("%v", index)
	labelClass := "validator-index"
	if name != "" {
		nameLabel = html.EscapeString(name)
		labelClass = "validator-name"
	}
	return template.HTML(fmt.Sprintf(`<span class="validator-label %v">%v <a href="/validator/%v">%v</a></span>`, labelClass, iconHTML, index, nameLabel))
}

// builderTooltipLabel renders "name (index)" when the builder has a known name and
// "builder <index>" otherwise.
func builderTooltipLabel(index uint64, name string) string {
	if name != "" {
		return fmt.Sprintf("%v (%v)", name, index)
	}
	return fmt.Sprintf("builder %v", index)
}

func FormatValidatorNameWithIndex(index uint64, name string) template.HTML {
	if name != "" {
		return template.HTML(fmt.Sprintf("<span class=\"validator-label validator-name\">%v (%v)</span>", html.EscapeString(name), index))
	}
	return template.HTML(fmt.Sprintf("<span class=\"validator-label validator-index\">%v</span>", index))
}

func FormatBuilder(index uint64, name string) template.HTML {
	return formatBuilder(index, name, "", "fa-hard-hat mr-2", false)
}

// FormatInactiveBuilder renders a builder whose index has been reused by a different builder
// (EIP-8282). Since the index no longer identifies this pubkey, it links to the details page by
// pubkey instead of by index.
func FormatInactiveBuilder(pubkey []byte) template.HTML {
	return template.HTML(fmt.Sprintf("<span class=\"builder-label builder-index\"><i class=\"fas fa-hard-hat mr-2\"></i> <a href=\"/builder/0x%x\" data-bs-toggle=\"tooltip\" data-bs-placement=\"top\" data-bs-title=\"This builder's index was reused by a different builder\">(inactive)</a></span>", pubkey))
}

func FormatBuilderWithIndex(index uint64, name string) template.HTML {
	return formatBuilder(index, name, "", "fa-hard-hat mr-2", true)
}

func FormatBuilderWithURL(index uint64, name string, externalURL string) template.HTML {
	return formatBuilder(index, name, externalURL, "fa-hard-hat mr-2", false)
}

func FormatBuilderWithIndexAndURL(index uint64, name string, externalURL string) template.HTML {
	return formatBuilder(index, name, externalURL, "fa-hard-hat mr-2", true)
}

func formatBuilder(index uint64, name string, externalURL string, icon string, withIndex bool) template.HTML {
	if index == math.MaxUint64 {
		// self-built blocks have no builder; use the house icon (matches the proposer build-source icon)
		return template.HTML("<span class=\"builder-label builder-index\"><i class=\"fas fa-house mr-2\"></i> Self-built</span>")
	}

	// The label always links to the builder details page. When the buildoor inventory knows the
	// instance's API URL it is shown on hover only, never printed inline or linked to.
	tooltip := ""
	if externalURL != "" {
		tooltip = fmt.Sprintf(" data-bs-toggle=\"tooltip\" data-bs-placement=\"top\" data-bs-title=\"%v\"", html.EscapeString(externalURL))
	}

	if name != "" {
		var nameLabel string
		if withIndex {
			nameLabel = fmt.Sprintf("%v (%v)", html.EscapeString(name), index)
		} else {
			nameLabel = html.EscapeString(name)
		}
		return template.HTML(fmt.Sprintf("<span class=\"builder-label builder-name\"><i class=\"fas %v\"></i> <a href=\"/builder/%v\"%v>%v</a></span>", icon, index, tooltip, nameLabel))
	}
	return template.HTML(fmt.Sprintf("<span class=\"builder-label builder-index\"><i class=\"fas %v\"></i> <a href=\"/builder/%v\"%v>%v</a></span>", icon, index, tooltip, index))
}

func FormatRecentTimeShort(ts time.Time) template.HTML {
	duration := time.Until(ts)
	var timeStr string
	absDuraction := duration.Abs()
	if absDuraction < 1*time.Second {
		return template.HTML("now")
	} else if absDuraction < 60*time.Second {
		timeStr = fmt.Sprintf("%v sec.", uint(absDuraction.Seconds()))
	} else if absDuraction < 60*time.Minute {
		timeStr = fmt.Sprintf("%v min.", uint(absDuraction.Minutes()))
	} else if absDuraction < 24*time.Hour {
		timeStr = fmt.Sprintf("%v hr.", uint(absDuraction.Hours()))
	} else {
		timeStr = fmt.Sprintf("%v day.", uint(absDuraction.Hours()/24))
	}
	if duration < 0 {
		return template.HTML(fmt.Sprintf("%v ago", timeStr))
	} else {
		return template.HTML(fmt.Sprintf("in %v", timeStr))
	}
}

// FormatArrivalMs renders a block arrival time colorized by speed. The
// thresholds and colors are duplicated in timeColor() in
// templates/slot/arrival.html, which colors the same values client side;
// change both together.
func FormatArrivalMs(ms uint32) template.HTML {
	color := "#f46a6a"

	switch {
	case ms < 1000:
		color = "#34c38f"
	case ms < 2000:
		color = "#7bc96f"
	case ms < 3000:
		color = "#f1b44c"
	case ms < 4000:
		color = "#f0824c"
	}

	value := fmt.Sprintf("%dms", ms)
	if ms >= 1000 {
		value = fmt.Sprintf("%.2fs", float64(ms)/1000)
	}

	return template.HTML(fmt.Sprintf("<span style=%q>%s</span>", "color: "+color, value))
}

func FormatGraffiti(graffiti []byte) template.HTML {
	return template.HTML(fmt.Sprintf("<span class=\"graffiti-label\" data-graffiti=\"%#x\">%s</span>", graffiti, html.EscapeString(string(graffiti))))
}

// FormatSlotStatusTooltip returns "Block: <X>, Payload: <Y>" for the
// status pill on slot list views. Accepts the raw enum codes used in
// dbtypes.SlotStatus / dbtypes.PayloadStatus; widened to any so the
// same template helper can be called from models that store status as
// uint8 (filtered views) or uint64 (index page).
func FormatSlotStatusTooltip(blockStatus, payloadStatus any) string {
	asInt := func(v any) int64 {
		switch x := v.(type) {
		case uint8:
			return int64(x)
		case uint16:
			return int64(x)
		case uint32:
			return int64(x)
		case uint64:
			return int64(x)
		case int8:
			return int64(x)
		case int16:
			return int64(x)
		case int32:
			return int64(x)
		case int64:
			return x
		case int:
			return int64(x)
		}
		return -1
	}

	var bs string
	switch asInt(blockStatus) {
	case 0:
		bs = "Missed"
	case 1:
		bs = "Canonical"
	case 2:
		bs = "Orphaned"
	default:
		bs = "Unknown"
	}

	var ps string
	switch asInt(payloadStatus) {
	case 0:
		ps = "Missing"
	case 1:
		ps = "Revealed"
	case 2:
		ps = "Orphaned"
	default:
		ps = "Unknown"
	}

	return "Block: " + bs + "<br>Payload: " + ps
}

func formatWithdrawalHash(hash []byte) template.HTML {
	var colorClass string
	if hash[0] == 0x01 {
		colorClass = "text-success"
	} else if hash[0] == 0x02 {
		colorClass = "text-info"
	} else if hash[0] == 0xB0 {
		colorClass = "text-primary"
	} else {
		colorClass = "text-warning"
	}

	return template.HTML(fmt.Sprintf("<span class=\"text-monospace %s\">%#x</span><span class=\"text-monospace\">%x…%x</span>", colorClass, hash[:1], hash[1:2], hash[len(hash)-2:]))
}

func FormatWithdawalCredentials(hash []byte) template.HTML {
	if len(hash) == common.AddressLength {
		return FormatEthAddressLink(hash)
	}
	if len(hash) != 32 {
		return "INVALID CREDENTIALS"
	}

	// For 0x01, 0x02 or 0xB0 credentials, link to the address
	if hash[0] == 0x01 || hash[0] == 0x02 || hash[0] == 0xB0 {
		addr := fmt.Sprintf("0x%x", hash[12:])

		// Use local link when execution indexer is enabled
		if Config.ExecutionIndexer.Enabled {
			return template.HTML(fmt.Sprintf(`<a href="/address/%s">%v</a>`, addr, formatWithdrawalHash(hash)))
		}

		// Fall back to external explorer link
		if Config.Frontend.EthExplorerLink != "" {
			link, err := url.JoinPath(Config.Frontend.EthExplorerLink, "address", addr)
			if err == nil {
				return template.HTML(fmt.Sprintf(`<a href="%v">%v</a>`, link, formatWithdrawalHash(hash)))
			}
		}
	}

	return formatWithdrawalHash(hash)
}

// FormatGweiValue formats a gas value in Gwei
func FormatGweiValue(val uint64) string {
	return FormatFloat(float64(val)/float64(1e9), 2) + " Gwei"
}

// CalculatePercentage calculates the percentage of a value from a total
func CalculatePercentage(value uint64, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return float64(value) * 100 / float64(total)
}

// FormatByteAmount converts a byte count to a human-readable string with appropriate unit (B, kB, MB, GB)
func FormatByteAmount(bytes uint64) template.HTML {
	const unit = 1024
	if bytes < unit {
		return template.HTML(fmt.Sprintf("%d B", bytes))
	}
	div, exp := uint64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	value := float64(bytes) / float64(div)
	return template.HTML(fmt.Sprintf("%.2f %ciB", value, "kMGTPE"[exp]))
}

func FormatRecvDelay(delay int32) template.HTML {
	if delay == 0 {
		return template.HTML("-")
	}
	return template.HTML(fmt.Sprintf("%.2f s", float64(delay)/1000))
}

func formatAlertNumber(displayText string, value float64, yellowThreshold float64, redThreshold float64) template.HTML {
	switch {
	case value >= redThreshold:
		return template.HTML(fmt.Sprintf("<span class=\"text-danger\">%s</span>", displayText))
	case value >= yellowThreshold:
		return template.HTML(fmt.Sprintf("<span class=\"text-warning\">%s</span>", displayText))
	default:
		return template.HTML(displayText)
	}
}

// IsSystemContract checks if an address is a known system contract
func IsSystemContract(address []byte, systemContracts []*types.SystemContract) bool {
	addressStr := common.BytesToAddress(address).Hex()
	for _, sc := range systemContracts {
		if sc.Address == addressStr {
			return true
		}
	}
	return false
}

// GetSystemContractName returns the name of a system contract if it exists
func GetSystemContractName(address []byte, systemContracts []*types.SystemContract) string {
	addressStr := common.BytesToAddress(address).Hex()
	for _, sc := range systemContracts {
		if sc.Address == addressStr {
			return sc.Name
		}
	}
	return ""
}

// CalculateBalanceDiff calculates the difference between two balance byte arrays and returns formatted result
func CalculateBalanceDiff(current []byte, previous []byte) template.HTML {
	currentBig := new(big.Int).SetBytes(current)
	previousBig := new(big.Int).SetBytes(previous)

	diff := new(big.Int).Sub(currentBig, previousBig)

	if diff.Sign() == 0 {
		return template.HTML("")
	}

	isPositive := diff.Sign() > 0
	absDiff := new(big.Int).Abs(diff)
	formattedDiff := FormatAmount(absDiff, "ETH", 18)

	var class string
	var sign string
	if isPositive {
		class = "positive"
		sign = "+"
	} else {
		class = "negative"
		sign = "-"
	}

	return template.HTML(fmt.Sprintf(`<span class="bal-balance-diff %s">(%s%s)</span>`,
		class, sign, formattedDiff))
}
