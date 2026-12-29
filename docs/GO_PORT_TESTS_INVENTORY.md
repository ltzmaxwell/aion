# Go 1.26.5 Phase 2 Test Inventory

Complete per-`Test*` disposition across all 33 Go 1.26.5 test files cited in `docs/GO_PORT_LEDGER.md` (620 `Test*` functions total: 209 adapted, 316 deferred to Phase 3, 95 skipped by `SPEC.md` / `docs/DIFFERENCES_FROM_GO.md` / Go-only internals). Verified by `TestGoPortInventoryCoversAllGoTests` in `src/go_port_ledger_test.go`.

| Package | Go 1.26.5 file | Go test | Status | Reason |
| :--- | :--- | :--- | :--- | :--- |
| `std/strings` | `src/strings/strings_test.go` | `TestLines` | `deferred` | missing Go strings API: Lines (Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestIndex` | `adapted` | core vectors ported via `Index` in go_port_test.ao |
| `std/strings` | `src/strings/strings_test.go` | `TestLastIndex` | `adapted` | core vectors ported via `LastIndex` in go_port_test.ao |
| `std/strings` | `src/strings/strings_test.go` | `TestIndexAny` | `adapted` | core vectors ported via `IndexAny` in go_port_test.ao |
| `std/strings` | `src/strings/strings_test.go` | `TestLastIndexAny` | `deferred` | missing Go strings API: LastIndexAny (Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestIndexByte` | `adapted` | core vectors ported via `IndexByte` in go_port_test.ao |
| `std/strings` | `src/strings/strings_test.go` | `TestLastIndexByte` | `adapted` | core vectors ported via `LastIndexByte` in go_port_test.ao |
| `std/strings` | `src/strings/strings_test.go` | `TestIndexRandom` | `deferred` | randomized/exhaustive sweep deferred to Phase 3 (TestIndexRandom) |
| `std/strings` | `src/strings/strings_test.go` | `TestIndexRune` | `deferred` | missing Go strings API: IndexRune (Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestSplit` | `adapted` | core vectors ported via `Split` in go_port_test.ao |
| `std/strings` | `src/strings/strings_test.go` | `TestSplitAfter` | `deferred` | missing Go strings API: SplitAfter (Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestFields` | `adapted` | core vectors ported via `Fields` in go_port_test.ao |
| `std/strings` | `src/strings/strings_test.go` | `TestFieldsFunc` | `deferred` | missing Go strings API: FieldsFunc (Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestMap` | `deferred` | missing Go strings API: Map (Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestToUpper` | `adapted` | core vectors ported via `ToUpper` in go_port_test.ao |
| `std/strings` | `src/strings/strings_test.go` | `TestToLower` | `adapted` | core vectors ported via `ToLower` in go_port_test.ao |
| `std/strings` | `src/strings/strings_test.go` | `TestToValidUTF8` | `deferred` | missing Go strings API: ToValidUTF8 (Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestSpecialCase` | `deferred` | missing Go strings API: SpecialCase (Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestTrimSpace` | `adapted` | core vectors ported via `TrimSpace`, `TrimLeftSpace`, `TrimRightSpace` in go_port_test.ao |
| `std/strings` | `src/strings/strings_test.go` | `TestTrim` | `deferred` | missing Go strings API: Trim (Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestTrimFunc` | `deferred` | missing Go strings API: TrimFunc (Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestIndexFunc` | `deferred` | missing Go strings API: IndexFunc (Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestCaseConsistency` | `deferred` | randomized/exhaustive sweep deferred to Phase 3 (TestCaseConsistency) |
| `std/strings` | `src/strings/strings_test.go` | `TestRepeat` | `adapted` | core vectors ported via `Repeat` (negative-count clamp per docs/DIFFERENCES_FROM_GO.md) |
| `std/strings` | `src/strings/strings_test.go` | `TestRepeatCatchesOverflow` | `skipped` | SPEC §4.4 (no recover() for panic tests) & docs/DIFFERENCES_FROM_GO.md (Repeat clamps negative count) |
| `std/strings` | `src/strings/strings_test.go` | `TestRunes` | `deferred` | missing Go strings API: Runes (Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestReadByte` | `deferred` | missing Go strings API: ReadByte (Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestReadRune` | `deferred` | missing Go strings API: ReadRune (Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestUnreadRuneError` | `deferred` | missing Go strings API: UnreadRuneError (Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestReplace` | `adapted` | unbounded-count vectors ported via `ReplaceAll` (finite-n `Replace` deferred to Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestTitle` | `deferred` | missing Go strings API: Title (Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestContains` | `adapted` | core vectors ported via `Contains` in go_port_test.ao |
| `std/strings` | `src/strings/strings_test.go` | `TestContainsAny` | `deferred` | missing Go strings API: ContainsAny (Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestContainsRune` | `deferred` | missing Go strings API: ContainsRune (Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestContainsFunc` | `deferred` | missing Go strings API: ContainsFunc (Phase 3) |
| `std/strings` | `src/strings/strings_test.go` | `TestEqualFold` | `adapted` | core vectors ported via `EqualFold` in go_port_test.ao |
| `std/strings` | `src/strings/strings_test.go` | `TestCount` | `adapted` | core vectors ported via `Count` in go_port_test.ao |
| `std/strings` | `src/strings/strings_test.go` | `TestCut` | `adapted` | core vectors ported via `Cut` in go_port_test.ao |
| `std/strings` | `src/strings/strings_test.go` | `TestCutPrefix` | `adapted` | core vectors ported via `CutPrefix` in go_port_test.ao |
| `std/strings` | `src/strings/strings_test.go` | `TestCutSuffix` | `adapted` | core vectors ported via `CutSuffix` in go_port_test.ao |
| `std/strconv` | `src/internal/strconv/atob_test.go` | `TestParseBool` | `adapted` | all Go vectors ported via `ParseBool` in go_port_test.ao |
| `std/strconv` | `src/internal/strconv/atob_test.go` | `TestFormatBool` | `adapted` | all Go vectors ported via `FormatBool` in go_port_test.ao |
| `std/strconv` | `src/internal/strconv/atob_test.go` | `TestAppendBool` | `deferred` | missing Go strconv API or bit-size table: AppendBool (Phase 3) |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseUint32` | `deferred` | missing Go strconv API or bit-size table: ParseUint32 (Phase 3) |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseUint64` | `deferred` | missing Go strconv API or bit-size table: ParseUint64 (Phase 3) |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseUint64Base` | `deferred` | missing Go strconv API or bit-size table: ParseUint64Base (Phase 3) |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseInt32` | `adapted` | core vectors ported via `ParseInt` in go_port_test.ao |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseInt64` | `adapted` | core vectors ported via `ParseInt` (overflow difference in docs/DIFFERENCES_FROM_GO.md) |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseInt64Base` | `adapted` | core vectors ported via `ParseInt` in go_port_test.ao |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseUint` | `deferred` | missing Go strconv API or bit-size table: ParseUint (Phase 3) |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseInt` | `adapted` | core vectors ported via `ParseInt` in go_port_test.ao |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestAtoi` | `adapted` | core vectors ported via `Atoi` (overflow difference in docs/DIFFERENCES_FROM_GO.md) |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseIntBitSize` | `adapted` | core bit-size checks ported via `ParseInt` in go_port_test.ao |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseUintBitSize` | `deferred` | missing Go strconv API or bit-size table: ParseUintBitSize (Phase 3) |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseIntBase` | `adapted` | core base checks ported via `ParseInt` in go_port_test.ao |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseUintBase` | `deferred` | missing Go strconv API or bit-size table: ParseUintBase (Phase 3) |
| `std/strconv` | `src/internal/strconv/itoa_test.go` | `TestItoa` | `adapted` | core vectors ported via `Itoa`, `FormatInt` in go_port_test.ao |
| `std/strconv` | `src/internal/strconv/itoa_test.go` | `TestUitoa` | `adapted` | core vectors ported via `FormatUint` in go_port_test.ao |
| `std/strconv` | `src/internal/strconv/itoa_test.go` | `TestFormatUintVarlen` | `deferred` | missing Go strconv API or bit-size table: FormatUintVarlen (Phase 3) |
| `std/strconv` | `src/internal/strconv/atof_test.go` | `TestParseFloatPrefix` | `deferred` | missing Go strconv API or bit-size table: ParseFloatPrefix (Phase 3) |
| `std/strconv` | `src/internal/strconv/atof_test.go` | `TestAtof` | `adapted` | core vectors ported via `ParseFloat` (overflow difference in docs/DIFFERENCES_FROM_GO.md) |
| `std/strconv` | `src/internal/strconv/atof_test.go` | `TestAtofSlow` | `deferred` | randomized/bulk float accuracy sweep deferred to Phase 3 (TestAtofSlow) |
| `std/strconv` | `src/internal/strconv/atof_test.go` | `TestAtofRandom` | `deferred` | randomized/bulk float accuracy sweep deferred to Phase 3 (TestAtofRandom) |
| `std/strconv` | `src/internal/strconv/atof_test.go` | `TestRoundTrip` | `adapted` | core roundtrip checks ported via `ParseFloat`, `FormatFloat` in go_port_test.ao |
| `std/strconv` | `src/internal/strconv/atof_test.go` | `TestRoundTrip32` | `deferred` | missing Go strconv API or bit-size table: RoundTrip32 (Phase 3) |
| `std/strconv` | `src/internal/strconv/atof_test.go` | `TestParseFloatIncorrectBitSize` | `deferred` | missing Go strconv API or bit-size table: ParseFloatIncorrectBitSize (Phase 3) |
| `std/strconv` | `src/internal/strconv/ftoa_test.go` | `TestFtoa` | `adapted` | core vectors ported via `FormatFloat` in go_port_test.ao |
| `std/strconv` | `src/internal/strconv/ftoa_test.go` | `TestFtoaPowersOfTwo` | `adapted` | core powers-of-two checks ported via `FormatFloat` in go_port_test.ao |
| `std/strconv` | `src/internal/strconv/ftoa_test.go` | `TestFtoaRandom` | `deferred` | randomized/bulk float accuracy sweep deferred to Phase 3 (TestFtoaRandom) |
| `std/strconv` | `src/internal/strconv/ftoa_test.go` | `TestFormatFloatInvalidBitSize` | `deferred` | missing Go strconv API or bit-size table: FormatFloatInvalidBitSize (Phase 3) |
| `std/strconv` | `src/strconv/quote_test.go` | `TestIsPrint` | `deferred` | missing Go strconv API or bit-size table: IsPrint (Phase 3) |
| `std/strconv` | `src/strconv/quote_test.go` | `TestIsGraphic` | `deferred` | missing Go strconv API or bit-size table: IsGraphic (Phase 3) |
| `std/strconv` | `src/strconv/quote_test.go` | `TestQuote` | `adapted` | core vectors ported via `Quote` in go_port_test.ao |
| `std/strconv` | `src/strconv/quote_test.go` | `TestQuoteToASCII` | `deferred` | missing Go strconv API or bit-size table: QuoteToASCII (Phase 3) |
| `std/strconv` | `src/strconv/quote_test.go` | `TestQuoteToGraphic` | `deferred` | missing Go strconv API or bit-size table: QuoteToGraphic (Phase 3) |
| `std/strconv` | `src/strconv/quote_test.go` | `TestQuoteRune` | `deferred` | missing Go strconv API or bit-size table: QuoteRune (Phase 3) |
| `std/strconv` | `src/strconv/quote_test.go` | `TestQuoteRuneToASCII` | `deferred` | missing Go strconv API or bit-size table: QuoteRuneToASCII (Phase 3) |
| `std/strconv` | `src/strconv/quote_test.go` | `TestQuoteRuneToGraphic` | `deferred` | missing Go strconv API or bit-size table: QuoteRuneToGraphic (Phase 3) |
| `std/strconv` | `src/strconv/quote_test.go` | `TestCanBackquote` | `deferred` | missing Go strconv API or bit-size table: CanBackquote (Phase 3) |
| `std/strconv` | `src/strconv/quote_test.go` | `TestUnquote` | `adapted` | core vectors ported via `Unquote` in go_port_test.ao |
| `std/strconv` | `src/strconv/quote_test.go` | `TestUnquoteInvalidUTF8` | `deferred` | missing Go strconv API or bit-size table: UnquoteInvalidUTF8 (Phase 3) |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestConstants` | `skipped` | Go-specific exported RuneSelf/MaxRune/UTFMax constant assertions |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestFullRune` | `adapted` | core vectors ported via `FullRune` in go_port_test.ao |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestEncodeRune` | `adapted` | core vectors ported via `EncodeRune` in go_port_test.ao |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestAppendRune` | `adapted` | core vectors ported via `AppendRune` in go_port_test.ao |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestDecodeRune` | `adapted` | core vectors ported via `DecodeRune`, `DecodeRuneInString`, `DecodeLastRune`, `DecodeLastRuneInString` |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestDecodeSurrogateRune` | `adapted` | surrogate vectors ported via `DecodeRune`, `DecodeRuneInString` in go_port_test.ao |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestSequencing` | `deferred` | exhaustive 1,114,112-codepoint sweep deferred to Phase 3 (TestSequencing) |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestRuntimeConversion` | `skipped` | Go compiler string([]rune) runtime conversion test |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestDecodeInvalidSequence` | `adapted` | invalid-UTF-8 vectors ported via `DecodeRune`, `DecodeRuneInString` in go_port_test.ao |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestNegativeRune` | `adapted` | negative-rune checks ported via `EncodeRune`, `RuneLen`, `ValidRune` in go_port_test.ao |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestRuneCount` | `adapted` | core vectors ported via `RuneCount`, `RuneCountInString` in go_port_test.ao |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestRuneCountNonASCIIAllocation` | `skipped` | SPEC §4.2: Go testing.AllocsPerRun runtime allocation counter |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestRuneLen` | `adapted` | core vectors ported via `RuneLen` in go_port_test.ao |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestValid` | `adapted` | core vectors ported via `Valid`, `ValidString` in go_port_test.ao |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestValidRune` | `adapted` | core vectors ported via `ValidRune` in go_port_test.ao |
| `std/unicode` | `src/unicode/digit_test.go` | `TestDigit` | `adapted` | core vectors ported via `IsDigit` in go_port_test.ao |
| `std/unicode` | `src/unicode/digit_test.go` | `TestDigitOptimization` | `skipped` | Go internal RangeTable optimization test |
| `std/unicode` | `src/unicode/letter_test.go` | `TestIsLetter` | `adapted` | core vectors ported via `IsLetter` in go_port_test.ao |
| `std/unicode` | `src/unicode/letter_test.go` | `TestIsUpper` | `adapted` | core vectors ported via `IsUpper` in go_port_test.ao |
| `std/unicode` | `src/unicode/letter_test.go` | `TestTo` | `deferred` | missing Go unicode API: To (Phase 3) |
| `std/unicode` | `src/unicode/letter_test.go` | `TestToUpperCase` | `adapted` | core vectors ported via `ToUpperRune` in go_port_test.ao |
| `std/unicode` | `src/unicode/letter_test.go` | `TestToLowerCase` | `adapted` | core vectors ported via `ToLowerRune` in go_port_test.ao |
| `std/unicode` | `src/unicode/letter_test.go` | `TestToTitleCase` | `deferred` | missing Go unicode API: ToTitleCase (Phase 3) |
| `std/unicode` | `src/unicode/letter_test.go` | `TestIsSpace` | `adapted` | core vectors ported via `IsSpace` in go_port_test.ao |
| `std/unicode` | `src/unicode/letter_test.go` | `TestLetterOptimizations` | `skipped` | Go internal RangeTable optimization test |
| `std/unicode` | `src/unicode/letter_test.go` | `TestTurkishCase` | `deferred` | missing Go unicode API: TurkishCase (Phase 3) |
| `std/unicode` | `src/unicode/letter_test.go` | `TestSimpleFold` | `adapted` | core vectors ported via `Fold` in go_port_test.ao |
| `std/unicode` | `src/unicode/letter_test.go` | `TestCalibrate` | `skipped` | Go internal table-lookup calibration test |
| `std/unicode` | `src/unicode/letter_test.go` | `TestLatinOffset` | `skipped` | Go internal RangeTable.LatinOffset field test |
| `std/unicode` | `src/unicode/letter_test.go` | `TestSpecialCaseNoMapping` | `deferred` | missing Go unicode API: SpecialCaseNoMapping (Phase 3) |
| `std/unicode` | `src/unicode/letter_test.go` | `TestNegativeRune` | `adapted` | negative-rune checks ported via `IsLetter`, `IsDigit`, `IsSpace`, `IsPrint`, `IsControl` |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestIsControlLatin1` | `adapted` | Latin-1 sweep ported via `IsControl` in go_port_test.ao |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestIsLetterLatin1` | `adapted` | Latin-1 sweep ported via `IsLetter` in go_port_test.ao |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestIsUpperLatin1` | `adapted` | Latin-1 sweep ported via `IsUpper` in go_port_test.ao |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestIsLowerLatin1` | `adapted` | Latin-1 sweep ported via `IsLower` in go_port_test.ao |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestNumberLatin1` | `deferred` | missing Go unicode API: NumberLatin1 (Phase 3) |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestIsPrintLatin1` | `adapted` | Latin-1 sweep ported via `IsPrint` in go_port_test.ao |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestIsGraphicLatin1` | `deferred` | missing Go unicode API: IsGraphicLatin1 (Phase 3) |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestIsPunctLatin1` | `adapted` | Latin-1 sweep ported via `IsPunct` in go_port_test.ao |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestIsSpaceLatin1` | `adapted` | Latin-1 sweep ported via `IsSpace` in go_port_test.ao |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestIsSymbolLatin1` | `deferred` | missing Go unicode API: IsSymbolLatin1 (Phase 3) |
| `std/path` | `src/path/path_test.go` | `TestClean` | `adapted` | all Go vectors ported via `Clean` in go_port_test.ao |
| `std/path` | `src/path/path_test.go` | `TestCleanMallocs` | `skipped` | SPEC §4.2: Go testing.AllocsPerRun runtime allocation counter |
| `std/path` | `src/path/path_test.go` | `TestSplit` | `adapted` | all Go vectors ported via `Split` in go_port_test.ao |
| `std/path` | `src/path/path_test.go` | `TestJoin` | `adapted` | all Go vectors ported via `Join` in go_port_test.ao |
| `std/path` | `src/path/path_test.go` | `TestExt` | `adapted` | all Go vectors ported via `Ext` in go_port_test.ao |
| `std/path` | `src/path/path_test.go` | `TestBase` | `adapted` | all Go vectors ported via `Base` in go_port_test.ao |
| `std/path` | `src/path/path_test.go` | `TestDir` | `adapted` | all Go vectors ported via `Dir` in go_port_test.ao |
| `std/path` | `src/path/path_test.go` | `TestIsAbs` | `adapted` | all Go vectors ported via `IsAbs` in go_port_test.ao |
| `std/path` | `src/path/match_test.go` | `TestMatch` | `adapted` | core Go glob vectors ported via `Match` in go_port_test.ao |
| `std/sort` | `src/sort/sort_test.go` | `TestSortIntSlice` | `adapted` | core vectors ported via `Ints`, `IntsAreSorted` in go_port_test.ao |
| `std/sort` | `src/sort/sort_test.go` | `TestSortFloat64Slice` | `deferred` | missing Go sort API: SortFloat64Slice (Phase 3) |
| `std/sort` | `src/sort/sort_test.go` | `TestSortFloat64sCompareSlicesSort` | `deferred` | missing Go sort API: SortFloat64sCompareSlicesSort (Phase 3) |
| `std/sort` | `src/sort/sort_test.go` | `TestSortStringSlice` | `adapted` | core vectors ported via `Strings`, `StringsAreSorted` in go_port_test.ao |
| `std/sort` | `src/sort/sort_test.go` | `TestInts` | `adapted` | core vectors ported via `Ints`, `IntsAreSorted` in go_port_test.ao |
| `std/sort` | `src/sort/sort_test.go` | `TestFloat64s` | `deferred` | missing Go sort API: Float64s (Phase 3) |
| `std/sort` | `src/sort/sort_test.go` | `TestStrings` | `adapted` | core vectors ported via `Strings`, `StringsAreSorted` in go_port_test.ao |
| `std/sort` | `src/sort/sort_test.go` | `TestSlice` | `deferred` | missing Go sort API: Slice (Phase 3) |
| `std/sort` | `src/sort/sort_test.go` | `TestSortLarge_Random` | `deferred` | large/adversarial sort/search stress test or sort.Interface deferred to Phase 3 (TestSortLarge_Random) |
| `std/sort` | `src/sort/sort_test.go` | `TestReverseSortIntSlice` | `deferred` | large/adversarial sort/search stress test or sort.Interface deferred to Phase 3 (TestReverseSortIntSlice) |
| `std/sort` | `src/sort/sort_test.go` | `TestBreakPatterns` | `deferred` | large/adversarial sort/search stress test or sort.Interface deferred to Phase 3 (TestBreakPatterns) |
| `std/sort` | `src/sort/sort_test.go` | `TestReverseRange` | `deferred` | large/adversarial sort/search stress test or sort.Interface deferred to Phase 3 (TestReverseRange) |
| `std/sort` | `src/sort/sort_test.go` | `TestNonDeterministicComparison` | `deferred` | large/adversarial sort/search stress test or sort.Interface deferred to Phase 3 (TestNonDeterministicComparison) |
| `std/sort` | `src/sort/sort_test.go` | `TestSortBM` | `skipped` | Go internal sort benchmark/comparison-count test |
| `std/sort` | `src/sort/sort_test.go` | `TestHeapsortBM` | `skipped` | Go internal heapsort benchmark test |
| `std/sort` | `src/sort/sort_test.go` | `TestStableBM` | `skipped` | Go internal stable-sort benchmark test |
| `std/sort` | `src/sort/sort_test.go` | `TestAdversary` | `deferred` | large/adversarial sort/search stress test or sort.Interface deferred to Phase 3 (TestAdversary) |
| `std/sort` | `src/sort/sort_test.go` | `TestStableInts` | `deferred` | missing Go sort API: StableInts (Phase 3) |
| `std/sort` | `src/sort/sort_test.go` | `TestStability` | `deferred` | missing Go sort API: Stability (Phase 3) |
| `std/sort` | `src/sort/sort_test.go` | `TestCountStableOps` | `skipped` | Go internal sort operation-count instrumentation |
| `std/sort` | `src/sort/sort_test.go` | `TestCountSortOps` | `skipped` | Go internal sort operation-count instrumentation |
| `std/sort` | `src/sort/search_test.go` | `TestSearch` | `deferred` | missing Go sort API: Search (Phase 3) |
| `std/sort` | `src/sort/search_test.go` | `TestFind` | `deferred` | missing Go sort API: Find (Phase 3) |
| `std/sort` | `src/sort/search_test.go` | `TestSearchEfficiency` | `deferred` | large/adversarial sort/search stress test or sort.Interface deferred to Phase 3 (TestSearchEfficiency) |
| `std/sort` | `src/sort/search_test.go` | `TestSearchWrappers` | `adapted` | int-slice search vectors ported via `SearchInts` (`SearchStrings`/`SearchFloat64s` deferred to Phase 3) |
| `std/sort` | `src/sort/search_test.go` | `TestSearchWrappersDontAlloc` | `skipped` | SPEC §4.2: Go testing.AllocsPerRun runtime allocation counter |
| `std/sort` | `src/sort/search_test.go` | `TestSearchExhaustive` | `deferred` | large/adversarial sort/search stress test or sort.Interface deferred to Phase 3 (TestSearchExhaustive) |
| `std/sort` | `src/sort/search_test.go` | `TestFindExhaustive` | `deferred` | large/adversarial sort/search stress test or sort.Interface deferred to Phase 3 (TestFindExhaustive) |
| `std/slices` | `src/slices/slices_test.go` | `TestEqual` | `deferred` | missing Go slices API: Equal (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestEqualFunc` | `adapted` | core vectors ported via `EqualBy` in go_port_test.ao |
| `std/slices` | `src/slices/slices_test.go` | `TestCompare` | `deferred` | missing Go slices API: Compare (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestCompareFunc` | `deferred` | missing Go slices API: CompareFunc (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestIndex` | `deferred` | missing Go slices API: Index (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestIndexFunc` | `adapted` | core vectors ported via `IndexFunc` in go_port_test.ao |
| `std/slices` | `src/slices/slices_test.go` | `TestContains` | `deferred` | missing Go slices API: Contains (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestContainsFunc` | `adapted` | core vectors ported via `ContainsFunc` in go_port_test.ao |
| `std/slices` | `src/slices/slices_test.go` | `TestInsert` | `deferred` | missing Go slices API: Insert (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestInsertOverlap` | `deferred` | missing Go slices API: InsertOverlap (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestInsertPanics` | `skipped` | SPEC §4.4: requires recover() to assert slice panic |
| `std/slices` | `src/slices/slices_test.go` | `TestDelete` | `deferred` | missing Go slices API: Delete (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestDeleteFunc` | `deferred` | missing Go slices API: DeleteFunc (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestDeletePanics` | `skipped` | SPEC §4.4: requires recover() to assert slice panic |
| `std/slices` | `src/slices/slices_test.go` | `TestDeleteClearTail` | `deferred` | missing Go slices API: DeleteClearTail (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestDeleteFuncClearTail` | `deferred` | missing Go slices API: DeleteFuncClearTail (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestClone` | `adapted` | core vectors ported via `Clone` in go_port_test.ao |
| `std/slices` | `src/slices/slices_test.go` | `TestCompact` | `deferred` | missing Go slices API: Compact (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestCompactFunc` | `deferred` | missing Go slices API: CompactFunc (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestCompactClearTail` | `deferred` | missing Go slices API: CompactClearTail (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestCompactFuncClearTail` | `deferred` | missing Go slices API: CompactFuncClearTail (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestGrow` | `deferred` | missing Go slices API: Grow (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestClip` | `deferred` | missing Go slices API: Clip (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestReverse` | `adapted` | core vectors ported via `Reverse` in go_port_test.ao |
| `std/slices` | `src/slices/slices_test.go` | `TestReplace` | `deferred` | missing Go slices API: Replace (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestReplacePanics` | `skipped` | SPEC §4.4: requires recover() to assert slice panic |
| `std/slices` | `src/slices/slices_test.go` | `TestReplaceGrow` | `deferred` | missing Go slices API: ReplaceGrow (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestReplaceClearTail` | `deferred` | missing Go slices API: ReplaceClearTail (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestReplaceOverlap` | `deferred` | missing Go slices API: ReplaceOverlap (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestReplaceEndClearTail` | `deferred` | missing Go slices API: ReplaceEndClearTail (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestInsertGrowthRate` | `deferred` | missing Go slices API: InsertGrowthRate (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestReplaceGrowthRate` | `deferred` | missing Go slices API: ReplaceGrowthRate (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestInference` | `skipped` | Go generic type-inference compiler test |
| `std/slices` | `src/slices/slices_test.go` | `TestConcat` | `adapted` | core vectors ported via `Concat` in go_port_test.ao |
| `std/slices` | `src/slices/slices_test.go` | `TestConcat_too_large` | `skipped` | SPEC §4.4: requires recover() to assert overflow panic |
| `std/slices` | `src/slices/slices_test.go` | `TestRepeat` | `deferred` | missing Go slices API: Repeat (Phase 3) |
| `std/slices` | `src/slices/slices_test.go` | `TestRepeatPanics` | `skipped` | SPEC §4.4: requires recover() to assert slice panic |
| `std/slices` | `src/slices/slices_test.go` | `TestIssue68488` | `skipped` | Go nil-vs-empty slice pointer-aliasing test (Aion slices are CoW values) |
| `std/slices` | `src/slices/slices_test.go` | `TestNilness` | `skipped` | Go nil-vs-empty slice distinction (Aion has no nil slices) |
| `std/slices` | `src/slices/sort_test.go` | `TestSortIntSlice` | `deferred` | missing Go slices API: SortIntSlice (Phase 3) |
| `std/slices` | `src/slices/sort_test.go` | `TestSortFuncIntSlice` | `adapted` | core vectors ported via `SortBy`, `IsSortedBy` in go_port_test.ao |
| `std/slices` | `src/slices/sort_test.go` | `TestSortFloat64Slice` | `deferred` | missing Go slices API: SortFloat64Slice (Phase 3) |
| `std/slices` | `src/slices/sort_test.go` | `TestSortStringSlice` | `deferred` | missing Go slices API: SortStringSlice (Phase 3) |
| `std/slices` | `src/slices/sort_test.go` | `TestSortLarge_Random` | `deferred` | large randomized sort stress test deferred to Phase 3 (TestSortLarge_Random) |
| `std/slices` | `src/slices/sort_test.go` | `TestStability` | `deferred` | missing Go slices API: Stability (Phase 3) |
| `std/slices` | `src/slices/sort_test.go` | `TestMinMax` | `deferred` | missing Go slices API: MinMax (Phase 3) |
| `std/slices` | `src/slices/sort_test.go` | `TestMinMaxNaNs` | `deferred` | missing Go slices API: MinMaxNaNs (Phase 3) |
| `std/slices` | `src/slices/sort_test.go` | `TestMinMaxPanics` | `skipped` | SPEC §4.4: requires recover() to assert slice panic |
| `std/slices` | `src/slices/sort_test.go` | `TestBinarySearch` | `deferred` | missing Go slices API: BinarySearch (Phase 3) |
| `std/slices` | `src/slices/sort_test.go` | `TestBinarySearchInts` | `deferred` | missing Go slices API: BinarySearchInts (Phase 3) |
| `std/slices` | `src/slices/sort_test.go` | `TestBinarySearchFloats` | `deferred` | missing Go slices API: BinarySearchFloats (Phase 3) |
| `std/slices` | `src/slices/sort_test.go` | `TestBinarySearchFunc` | `adapted` | core vectors ported via `BinarySearchBy` in go_port_test.ao |
| `std/maps` | `src/maps/maps_test.go` | `TestEqual` | `deferred` | missing Go maps API: Equal (Phase 3) |
| `std/maps` | `src/maps/maps_test.go` | `TestEqualFunc` | `adapted` | core vectors ported via `EqualBy` in go_port_test.ao |
| `std/maps` | `src/maps/maps_test.go` | `TestClone` | `adapted` | core vectors ported via `Clone` in go_port_test.ao |
| `std/maps` | `src/maps/maps_test.go` | `TestCloneNil` | `skipped` | SPEC §2.2: Aion Map is a value type with no nil map |
| `std/maps` | `src/maps/maps_test.go` | `TestCopy` | `adapted` | core vectors ported via `CopyInto` (non-aliased per SPEC §5.5) |
| `std/maps` | `src/maps/maps_test.go` | `TestDeleteFunc` | `adapted` | core vectors ported via `DeleteFunc` in go_port_test.ao |
| `std/maps` | `src/maps/maps_test.go` | `TestCloneWithDelete` | `adapted` | clone-isolation check ported via `Clone` in go_port_test.ao |
| `std/maps` | `src/maps/maps_test.go` | `TestCloneWithMapAssign` | `adapted` | clone-isolation check ported via `Clone` in go_port_test.ao |
| `std/maps` | `src/maps/maps_test.go` | `TestCloneLarge` | `deferred` | large-map stress test deferred to Phase 3 (TestCloneLarge) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestLines` | `deferred` | missing Go bytes/Buffer API: Lines (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestEqual` | `adapted` | core vectors ported via `Equal` in go_port_test.ao |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestEqualExhaustive` | `deferred` | large/exhaustive bytes or Buffer stress test deferred to Phase 3 (TestEqualExhaustive) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestNotEqual` | `adapted` | core vectors ported via `Equal` in go_port_test.ao |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestIndex` | `adapted` | core vectors ported via `Index` in go_port_test.ao |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestLastIndex` | `deferred` | missing Go bytes/Buffer API: LastIndex (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestIndexAny` | `deferred` | missing Go bytes/Buffer API: IndexAny (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestLastIndexAny` | `deferred` | missing Go bytes/Buffer API: LastIndexAny (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestIndexByte` | `adapted` | core vectors ported via `IndexByte` in go_port_test.ao |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestLastIndexByte` | `adapted` | core vectors ported via `LastIndexByte` in go_port_test.ao |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestIndexByteBig` | `deferred` | large/exhaustive bytes or Buffer stress test deferred to Phase 3 (TestIndexByteBig) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestIndexByteSmall` | `deferred` | large/exhaustive bytes or Buffer stress test deferred to Phase 3 (TestIndexByteSmall) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestIndexRune` | `deferred` | missing Go bytes/Buffer API: IndexRune (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestCountByte` | `deferred` | missing Go bytes/Buffer API: CountByte (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestCountByteNoMatch` | `deferred` | missing Go bytes/Buffer API: CountByteNoMatch (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestSplit` | `adapted` | core vectors ported via `Split` in go_port_test.ao |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestSplitAfter` | `deferred` | missing Go bytes/Buffer API: SplitAfter (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestFields` | `deferred` | missing Go bytes/Buffer API: Fields (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestFieldsFunc` | `deferred` | missing Go bytes/Buffer API: FieldsFunc (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestMap` | `deferred` | missing Go bytes/Buffer API: Map (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestToUpper` | `adapted` | core vectors ported via `ToUpper` in go_port_test.ao |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestToLower` | `adapted` | core vectors ported via `ToLower` in go_port_test.ao |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestToValidUTF8` | `deferred` | missing Go bytes/Buffer API: ToValidUTF8 (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestTrimSpace` | `adapted` | core vectors ported via `TrimSpace` in go_port_test.ao |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestRepeat` | `adapted` | core vectors ported via `Repeat` (negative-count clamp per docs/DIFFERENCES_FROM_GO.md) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestRepeatCatchesOverflow` | `skipped` | SPEC §4.4 (no recover() for panic tests) & docs/DIFFERENCES_FROM_GO.md (Repeat clamps negative count) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestRunes` | `deferred` | missing Go bytes/Buffer API: Runes (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestTrim` | `deferred` | missing Go bytes/Buffer API: Trim (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestTrimFunc` | `deferred` | missing Go bytes/Buffer API: TrimFunc (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestIndexFunc` | `deferred` | missing Go bytes/Buffer API: IndexFunc (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestReplace` | `adapted` | unbounded-count vectors ported via `ReplaceAll` (finite-n `Replace` deferred to Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestTitle` | `deferred` | missing Go bytes/Buffer API: Title (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestToTitle` | `deferred` | missing Go bytes/Buffer API: ToTitle (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestEqualFold` | `deferred` | missing Go bytes/Buffer API: EqualFold (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestCut` | `deferred` | missing Go bytes/Buffer API: Cut (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestCutPrefix` | `deferred` | missing Go bytes/Buffer API: CutPrefix (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestCutSuffix` | `deferred` | missing Go bytes/Buffer API: CutSuffix (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestBufferGrowNegative` | `skipped` | SPEC §4.4: requires recover() to assert Buffer panic |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestBufferTruncateNegative` | `skipped` | SPEC §4.4: requires recover() to assert Buffer panic |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestBufferTruncateOutOfRange` | `skipped` | SPEC §4.4: requires recover() to assert Buffer panic |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestContains` | `adapted` | core vectors ported via `Contains` in go_port_test.ao |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestContainsAny` | `deferred` | missing Go bytes/Buffer API: ContainsAny (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestContainsRune` | `deferred` | missing Go bytes/Buffer API: ContainsRune (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestContainsFunc` | `deferred` | missing Go bytes/Buffer API: ContainsFunc (Phase 3) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestClone` | `deferred` | missing Go bytes/Buffer API: Clone (Phase 3) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestNewBuffer` | `deferred` | missing Go bytes/Buffer API: NewBuffer (Phase 3) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestNewBufferShallow` | `deferred` | missing Go bytes/Buffer API: NewBufferShallow (Phase 3) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestNewBufferString` | `adapted` | core vectors ported via `NewBufferString`, `ToStr` in go_port_test.ao |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestBasicOperations` | `adapted` | core Buffer ops ported via `WriteString`, `WriteByte`, `Read`, `ReadByte`, `Reset`, `UnreadLen` |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestLargeStringWrites` | `deferred` | large/exhaustive bytes or Buffer stress test deferred to Phase 3 (TestLargeStringWrites) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestLargeByteWrites` | `deferred` | large/exhaustive bytes or Buffer stress test deferred to Phase 3 (TestLargeByteWrites) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestLargeStringReads` | `deferred` | large/exhaustive bytes or Buffer stress test deferred to Phase 3 (TestLargeStringReads) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestLargeByteReads` | `deferred` | large/exhaustive bytes or Buffer stress test deferred to Phase 3 (TestLargeByteReads) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestMixedReadsAndWrites` | `deferred` | large/exhaustive bytes or Buffer stress test deferred to Phase 3 (TestMixedReadsAndWrites) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestCapWithPreallocatedSlice` | `skipped` | Go slice capacity/backing-array internals (Aion Buffer hides backing slice) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestCapWithSliceAndWrittenData` | `skipped` | Go slice capacity/backing-array internals (Aion Buffer hides backing slice) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestNil` | `skipped` | Aion has no nil Buffer receiver pointer |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestReadFrom` | `deferred` | missing Go bytes/Buffer API: ReadFrom (Phase 3) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestReadFromPanicReader` | `skipped` | SPEC §4.4: requires recover() to catch panic inside Reader |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestReadFromNegativeReader` | `deferred` | missing Go bytes/Buffer API: ReadFromNegativeReader (Phase 3) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestWriteTo` | `deferred` | missing Go bytes/Buffer API: WriteTo (Phase 3) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestWriteAppend` | `deferred` | missing Go bytes/Buffer API: WriteAppend (Phase 3) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestRuneIO` | `deferred` | missing Go bytes/Buffer API: RuneIO (Phase 3) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestWriteInvalidRune` | `deferred` | missing Go bytes/Buffer API: WriteInvalidRune (Phase 3) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestNext` | `deferred` | missing Go bytes/Buffer API: Next (Phase 3) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestReadBytes` | `deferred` | missing Go bytes/Buffer API: ReadBytes (Phase 3) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestReadString` | `deferred` | missing Go bytes/Buffer API: ReadString (Phase 3) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestPeek` | `deferred` | missing Go bytes/Buffer API: Peek (Phase 3) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestGrow` | `deferred` | missing Go bytes/Buffer API: Grow (Phase 3) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestGrowOverflow` | `skipped` | SPEC §4.4: requires recover() to assert ErrTooLarge panic |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestReadEmptyAtEOF` | `deferred` | missing Go bytes/Buffer API: ReadEmptyAtEOF (Phase 3) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestUnreadByte` | `deferred` | missing Go bytes/Buffer API: UnreadByte (Phase 3) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestBufferGrowth` | `skipped` | Go Buffer internal allocation-growth heuristic test |
| `std/bytes` | `src/bytes/compare_test.go` | `TestCompare` | `adapted` | core vectors ported via `Compare` in go_port_test.ao |
| `std/bytes` | `src/bytes/compare_test.go` | `TestCompareIdenticalSlice` | `adapted` | identical-slice checks ported via `Compare` in go_port_test.ao |
| `std/bytes` | `src/bytes/compare_test.go` | `TestCompareBytes` | `adapted` | lexicographic byte checks ported via `Compare` in go_port_test.ao |
| `std/bytes` | `src/bytes/compare_test.go` | `TestEndianBaseCompare` | `skipped` | Go internal architecture endianness helper test |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestEncode` | `adapted` | RFC 4648 vectors ported via `Encode` in go_port_test.ao |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestEncoder` | `deferred` | missing Go base64 API (streaming Encoder/Decoder, DecodedLen, or RawEncoding): Encoder (Phase 3) |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestEncoderBuffering` | `deferred` | missing Go base64 API (streaming Encoder/Decoder, DecodedLen, or RawEncoding): EncoderBuffering (Phase 3) |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecode` | `adapted` | RFC 4648 vectors ported via `Decode` in go_port_test.ao |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecoder` | `deferred` | missing Go base64 API (streaming Encoder/Decoder, DecodedLen, or RawEncoding): Decoder (Phase 3) |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecoderBuffering` | `deferred` | missing Go base64 API (streaming Encoder/Decoder, DecodedLen, or RawEncoding): DecoderBuffering (Phase 3) |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecodeCorrupt` | `adapted` | corrupt-input vectors ported via `Decode` in go_port_test.ao |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecodeBounds` | `skipped` | SPEC §4.4: requires recover() to assert short-dst panic |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestEncodedLen` | `adapted` | length checks ported via `EncodedLen` in go_port_test.ao |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecodedLen` | `deferred` | missing Go base64 API (streaming Encoder/Decoder, DecodedLen, or RawEncoding): DecodedLen (Phase 3) |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestBig` | `deferred` | large-payload base64 stress test deferred to Phase 3 (TestBig) |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestNewLineCharacters` | `adapted` | CR/LF ignore checks ported via `Decode` in go_port_test.ao |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecoderIssue3577` | `deferred` | missing Go base64 API (streaming Encoder/Decoder, DecodedLen, or RawEncoding): DecoderIssue3577 (Phase 3) |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecoderIssue4779` | `deferred` | missing Go base64 API (streaming Encoder/Decoder, DecodedLen, or RawEncoding): DecoderIssue4779 (Phase 3) |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecoderIssue7733` | `deferred` | missing Go base64 API (streaming Encoder/Decoder, DecodedLen, or RawEncoding): DecoderIssue7733 (Phase 3) |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecoderIssue15656` | `deferred` | missing Go base64 API (streaming Encoder/Decoder, DecodedLen, or RawEncoding): DecoderIssue15656 (Phase 3) |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecoderRaw` | `deferred` | missing Go base64 API (streaming Encoder/Decoder, DecodedLen, or RawEncoding): DecoderRaw (Phase 3) |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestEncode` | `adapted` | core vectors ported via `Encode`, `EncodedLen` in go_port_test.ao |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestDecode` | `adapted` | core vectors ported via `Decode`, `DecodedLen` in go_port_test.ao |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestEncodeToString` | `adapted` | string-encode vectors ported via `Encode` in go_port_test.ao |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestDecodeString` | `adapted` | string-decode vectors ported via `Decode` in go_port_test.ao |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestDecodeErr` | `adapted` | invalid-hex vectors ported via `Decode` in go_port_test.ao |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestDecodeStringErr` | `adapted` | invalid-hex string vectors ported via `Decode` in go_port_test.ao |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestEncoderDecoder` | `deferred` | missing Go hex API (streaming Encoder/Decoder or Dump/Dumper): EncoderDecoder (Phase 3) |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestDecoderErr` | `deferred` | missing Go hex API (streaming Encoder/Decoder or Dump/Dumper): DecoderErr (Phase 3) |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestDumper` | `deferred` | missing Go hex API (streaming Encoder/Decoder or Dump/Dumper): Dumper (Phase 3) |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestDumper_doubleclose` | `deferred` | missing Go hex API (streaming Encoder/Decoder or Dump/Dumper): Dumper_doubleclose (Phase 3) |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestDumper_earlyclose` | `deferred` | missing Go hex API (streaming Encoder/Decoder or Dump/Dumper): Dumper_earlyclose (Phase 3) |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestDump` | `deferred` | missing Go hex API (streaming Encoder/Decoder or Dump/Dumper): Dump (Phase 3) |
| `std/url` | `src/net/url/url_test.go` | `TestParse` | `adapted` | core URL parse vectors ported via `Parse` (Host/Port/User/Opaque differences in docs/DIFFERENCES_FROM_GO.md) |
| `std/url` | `src/net/url/url_test.go` | `TestParseRequestURI` | `deferred` | missing Go net/url API or Values multi-map test: ParseRequestURI (Phase 3) |
| `std/url` | `src/net/url/url_test.go` | `TestURLString` | `adapted` | formatting vectors ported via `ToStr` (formatting differences in docs/DIFFERENCES_FROM_GO.md) |
| `std/url` | `src/net/url/url_test.go` | `TestURLRedacted` | `deferred` | missing Go net/url API or Values multi-map test: URLRedacted (Phase 3) |
| `std/url` | `src/net/url/url_test.go` | `TestUnescape` | `adapted` | unescape vectors ported via `QueryUnescape`, `PathUnescape` in go_port_test.ao |
| `std/url` | `src/net/url/url_test.go` | `TestQueryEscape` | `adapted` | escape vectors ported via `QueryEscape` in go_port_test.ao |
| `std/url` | `src/net/url/url_test.go` | `TestPathEscape` | `adapted` | escape vectors ported via `PathEscape` in go_port_test.ao |
| `std/url` | `src/net/url/url_test.go` | `TestEncodeQuery` | `adapted` | query encode vectors ported via `EncodeQuery` in go_port_test.ao |
| `std/url` | `src/net/url/url_test.go` | `TestResolvePath` | `deferred` | missing Go net/url API or Values multi-map test: ResolvePath (Phase 3) |
| `std/url` | `src/net/url/url_test.go` | `TestResolveReference` | `deferred` | missing Go net/url API or Values multi-map test: ResolveReference (Phase 3) |
| `std/url` | `src/net/url/url_test.go` | `TestQueryValues` | `deferred` | missing Go net/url API or Values multi-map test: QueryValues (Phase 3) |
| `std/url` | `src/net/url/url_test.go` | `TestParseQuery` | `adapted` | query parse vectors ported via `ParseQuery` (last-value-wins & error differences in docs/DIFFERENCES_FROM_GO.md) |
| `std/url` | `src/net/url/url_test.go` | `TestParseQueryLimits` | `deferred` | missing Go net/url API or Values multi-map test: ParseQueryLimits (Phase 3) |
| `std/url` | `src/net/url/url_test.go` | `TestRequestURI` | `deferred` | missing Go net/url API or Values multi-map test: RequestURI (Phase 3) |
| `std/url` | `src/net/url/url_test.go` | `TestParseFailure` | `adapted` | invalid URL checks ported via `Parse` in go_port_test.ao |
| `std/url` | `src/net/url/url_test.go` | `TestParseErrors` | `adapted` | invalid URL error checks ported via `Parse` in go_port_test.ao |
| `std/url` | `src/net/url/url_test.go` | `TestStarRequest` | `deferred` | missing Go net/url API or Values multi-map test: StarRequest (Phase 3) |
| `std/url` | `src/net/url/url_test.go` | `TestShouldEscape` | `skipped` | Go unexported shouldEscape internal helper test |
| `std/url` | `src/net/url/url_test.go` | `TestURLErrorImplementsNetError` | `skipped` | Go net.Error interface assertion (Aion uses errors.Error) |
| `std/url` | `src/net/url/url_test.go` | `TestURLHostnameAndPort` | `adapted` | host/port extraction ported via `Parse` in go_port_test.ao |
| `std/url` | `src/net/url/url_test.go` | `TestJSON` | `skipped` | Go encoding/json.Marshaler reflection interface test |
| `std/url` | `src/net/url/url_test.go` | `TestGob` | `skipped` | Go encoding/gob.GobEncoder interface test (refused in docs/GO_PORT.md) |
| `std/url` | `src/net/url/url_test.go` | `TestNilUser` | `deferred` | missing Go net/url API or Values multi-map test: NilUser (Phase 3) |
| `std/url` | `src/net/url/url_test.go` | `TestInvalidUserPassword` | `deferred` | missing Go net/url API or Values multi-map test: InvalidUserPassword (Phase 3) |
| `std/url` | `src/net/url/url_test.go` | `TestRejectControlCharacters` | `adapted` | control-char rejection ported via `Parse` in go_port_test.ao |
| `std/url` | `src/net/url/url_test.go` | `TestJoinPath` | `deferred` | missing Go net/url API or Values multi-map test: JoinPath (Phase 3) |
| `std/url` | `src/net/url/url_test.go` | `TestParseStrictIpv6` | `adapted` | IPv6 literal checks ported via `Parse` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestNaN` | `adapted` | NaN checks ported via `Nan`, `IsNan` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestAcos` | `adapted` | special-value & domain checks ported via `Acos` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestAcosh` | `deferred` | missing Go math API or extended range table: Acosh (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestAsin` | `adapted` | special-value & domain checks ported via `Asin` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestAsinh` | `deferred` | missing Go math API or extended range table: Asinh (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestAtan` | `adapted` | special-value checks ported via `Atan` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestAtanh` | `deferred` | missing Go math API or extended range table: Atanh (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestAtan2` | `adapted` | quadrant & special-value checks ported via `Atan2` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestCbrt` | `adapted` | special-value & accuracy checks ported via `Cbrt` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestCeil` | `adapted` | special-value & rounding checks ported via `Ceil` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestCopysign` | `adapted` | sign-bit checks ported via `Copysign` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestCos` | `adapted` | special-value checks ported via `CosF64` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestCosh` | `adapted` | special-value checks ported via `Cosh` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestErf` | `deferred` | missing Go math API or extended range table: Erf (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestErfc` | `deferred` | missing Go math API or extended range table: Erfc (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestErfinv` | `deferred` | missing Go math API or extended range table: Erfinv (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestErfcinv` | `deferred` | missing Go math API or extended range table: Erfcinv (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestExp` | `adapted` | special-value checks ported via `ExpF64` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestExpm1` | `deferred` | missing Go math API or extended range table: Expm1 (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestExp2` | `adapted` | special-value checks ported via `Exp2` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestAbs` | `adapted` | special-value checks ported via `Abs` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestDim` | `adapted` | special-value checks ported via `Dim` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestFloor` | `adapted` | special-value & rounding checks ported via `Floor` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestMax` | `adapted` | special-value & signed-zero checks ported via `Max` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestMin` | `adapted` | special-value & signed-zero checks ported via `Min` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestMod` | `adapted` | special-value & exact-remainder checks ported via `Mod` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestFrexp` | `adapted` | special-value & decomposition checks ported via `Frexp` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestGamma` | `deferred` | missing Go math API or extended range table: Gamma (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestHypot` | `adapted` | special-value & overflow checks ported via `Hypot` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestHypotGo` | `skipped` | Go unexported hypot internal fallback test |
| `std/math` | `src/math/all_test.go` | `TestIlogb` | `deferred` | missing Go math API or extended range table: Ilogb (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestJ0` | `deferred` | missing Go math API or extended range table: J0 (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestJ1` | `deferred` | missing Go math API or extended range table: J1 (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestJn` | `deferred` | missing Go math API or extended range table: Jn (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestLdexp` | `adapted` | special-value & scaling checks ported via `Ldexp` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestLgamma` | `deferred` | missing Go math API or extended range table: Lgamma (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestLog` | `adapted` | special-value checks ported via `LogF64` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestLogb` | `deferred` | missing Go math API or extended range table: Logb (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestLog10` | `adapted` | special-value checks ported via `Log10` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestLog1p` | `deferred` | missing Go math API or extended range table: Log1p (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestLog2` | `adapted` | special-value checks ported via `Log2` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestModf` | `deferred` | missing Go math API or extended range table: Modf (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestNextafter32` | `deferred` | missing Go math API or extended range table: Nextafter32 (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestNextafter64` | `deferred` | missing Go math API or extended range table: Nextafter64 (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestPow` | `adapted` | special-value & edge-case checks ported via `PowF64` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestPow10` | `deferred` | missing Go math API or extended range table: Pow10 (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestRemainder` | `deferred` | missing Go math API or extended range table: Remainder (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestRound` | `adapted` | half-away-from-zero & special checks ported via `Round` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestRoundToEven` | `deferred` | missing Go math API or extended range table: RoundToEven (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestSignbit` | `adapted` | signed-zero & NaN sign checks ported via `Signbit` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestSin` | `adapted` | special-value checks ported via `SinF64` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestSincos` | `deferred` | missing Go math API or extended range table: Sincos (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestSinh` | `adapted` | special-value checks ported via `Sinh` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestSqrt` | `adapted` | special-value checks ported via `SqrtF64` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestTan` | `adapted` | special-value checks ported via `Tan` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestTanh` | `adapted` | special-value checks ported via `Tanh` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestTrunc` | `adapted` | special-value & truncation checks ported via `Trunc` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestY0` | `deferred` | missing Go math API or extended range table: Y0 (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestY1` | `deferred` | missing Go math API or extended range table: Y1 (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestYn` | `deferred` | missing Go math API or extended range table: Yn (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestFMA` | `deferred` | missing Go math API or extended range table: FMA (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestFMANegativeArgs` | `deferred` | missing Go math API or extended range table: FMANegativeArgs (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestLargeCos` | `deferred` | missing Go math API or extended range table: LargeCos (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestLargeSin` | `deferred` | missing Go math API or extended range table: LargeSin (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestLargeSincos` | `deferred` | missing Go math API or extended range table: LargeSincos (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestLargeTan` | `deferred` | missing Go math API or extended range table: LargeTan (Phase 3) |
| `std/math` | `src/math/all_test.go` | `TestTrigReduce` | `skipped` | Go unexported trigReduce internal helper test |
| `std/math` | `src/math/all_test.go` | `TestFloatMinMax` | `adapted` | IEEE-754 min/max checks ported via `Min`, `Max` in go_port_test.ao |
| `std/math` | `src/math/all_test.go` | `TestFloatMinima` | `skipped` | Go SmallestNonzeroFloat32/Float64 constant table test |
| `std/math` | `src/math/all_test.go` | `TestFloat32Sqrt` | `deferred` | missing Go math API or extended range table: Float32Sqrt (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestCopy` | `adapted` | core copy vectors ported via `Copy` in go_port_test.ao |
| `std/io` | `src/io/io_test.go` | `TestCopyNegative` | `adapted` | negative-n checks ported via `CopyN` in go_port_test.ao |
| `std/io` | `src/io/io_test.go` | `TestCopyBuffer` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): CopyBuffer (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestCopyBufferNil` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): CopyBufferNil (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestCopyReadFrom` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): CopyReadFrom (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestCopyWriteTo` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): CopyWriteTo (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestCopyPriority` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): CopyPriority (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestCopyReadErrWriteErr` | `adapted` | error-precedence & invalid-N checks ported via `Copy` in go_port_test.ao |
| `std/io` | `src/io/io_test.go` | `TestCopyN` | `adapted` | core CopyN & wantedAndErrReader checks ported via `CopyN` in go_port_test.ao |
| `std/io` | `src/io/io_test.go` | `TestCopyNReadFrom` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): CopyNReadFrom (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestCopyNWriteTo` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): CopyNWriteTo (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestCopyNEOF` | `adapted` | short-source EOF check ported via `CopyN` (partial-count difference in docs/DIFFERENCES_FROM_GO.md) |
| `std/io` | `src/io/io_test.go` | `TestReadAtLeast` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): ReadAtLeast (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestReadAtLeastWithDataAndEOF` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): ReadAtLeastWithDataAndEOF (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestReadAtLeastWithDataAndError` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): ReadAtLeastWithDataAndError (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestTeeReader` | `adapted` | TeeReader & failing-writer clamp checks ported via `NewTeeReader` in go_port_test.ao |
| `std/io` | `src/io/io_test.go` | `TestSectionReader_ReadAt` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): SectionReader_ReadAt (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestSectionReader_Seek` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): SectionReader_Seek (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestSectionReader_Size` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): SectionReader_Size (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestSectionReader_Max` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): SectionReader_Max (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestCopyLargeWriter` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): CopyLargeWriter (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestNopCloserWriterToForwarding` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): NopCloserWriterToForwarding (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestOffsetWriter_Seek` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): OffsetWriter_Seek (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestOffsetWriter_WriteAt` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): OffsetWriter_WriteAt (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestWriteAt_PositionPriorToBase` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): WriteAt_PositionPriorToBase (Phase 3) |
| `std/io` | `src/io/io_test.go` | `TestOffsetWriter_Write` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): OffsetWriter_Write (Phase 3) |
| `std/io` | `src/io/multi_test.go` | `TestMultiReader` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): MultiReader (Phase 3) |
| `std/io` | `src/io/multi_test.go` | `TestMultiReaderAsWriterTo` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): MultiReaderAsWriterTo (Phase 3) |
| `std/io` | `src/io/multi_test.go` | `TestMultiWriter` | `adapted` | fanout write checks ported via `NewMultiWriter` in go_port_test.ao |
| `std/io` | `src/io/multi_test.go` | `TestMultiWriter_String` | `adapted` | string-write fanout ported via `NewMultiWriter`, `WriteString` in go_port_test.ao |
| `std/io` | `src/io/multi_test.go` | `TestMultiWriter_WriteStringSingleAlloc` | `skipped` | SPEC §4.2: Go testing.AllocsPerRun runtime allocation counter |
| `std/io` | `src/io/multi_test.go` | `TestMultiWriter_StringCheckCall` | `skipped` | Go internal io.StringWriter interface dispatch check |
| `std/io` | `src/io/multi_test.go` | `TestMultiWriterSingleChainFlatten` | `skipped` | Go internal multiWriter slice-flattening optimization |
| `std/io` | `src/io/multi_test.go` | `TestMultiWriterError` | `adapted` | error & short-write checks ported via `NewMultiWriter` in go_port_test.ao |
| `std/io` | `src/io/multi_test.go` | `TestMultiReaderCopy` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): MultiReaderCopy (Phase 3) |
| `std/io` | `src/io/multi_test.go` | `TestMultiWriterCopy` | `adapted` | Copy into MultiWriter ported via `NewMultiWriter`, `Copy` in go_port_test.ao |
| `std/io` | `src/io/multi_test.go` | `TestMultiReaderFlatten` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): MultiReaderFlatten (Phase 3) |
| `std/io` | `src/io/multi_test.go` | `TestMultiReaderSingleByteWithEOF` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): MultiReaderSingleByteWithEOF (Phase 3) |
| `std/io` | `src/io/multi_test.go` | `TestMultiReaderFinalEOF` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): MultiReaderFinalEOF (Phase 3) |
| `std/io` | `src/io/multi_test.go` | `TestMultiReaderFreesExhaustedReaders` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): MultiReaderFreesExhaustedReaders (Phase 3) |
| `std/io` | `src/io/multi_test.go` | `TestInterleavedMultiReader` | `deferred` | missing Go io API (CopyBuffer/ReadAtLeast/MultiReader/SectionReader/OffsetWriter/NopCloser): InterleavedMultiReader (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReaderSimple` | `adapted` | core reads ported via `NewReader`, `Read`, `ReadByte` in go_port_test.ao |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReader` | `adapted` | buffered read/delimiter vectors ported via `NewReader`, `Read`, `ReadBytes`, `ReadString` |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestZeroReader` | `adapted` | empty-read retry checks ported via `NewReader`, `ReadString` in go_port_test.ao |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReadRune` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): ReadRune (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestUnreadRune` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): UnreadRune (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestNoUnreadRuneAfterPeek` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): NoUnreadRuneAfterPeek (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestNoUnreadByteAfterPeek` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): NoUnreadByteAfterPeek (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestNoUnreadRuneAfterDiscard` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): NoUnreadRuneAfterDiscard (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestNoUnreadByteAfterDiscard` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): NoUnreadByteAfterDiscard (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestNoUnreadRuneAfterWriteTo` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): NoUnreadRuneAfterWriteTo (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestNoUnreadByteAfterWriteTo` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): NoUnreadByteAfterWriteTo (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestUnreadByte` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): UnreadByte (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestUnreadByteMultiple` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): UnreadByteMultiple (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestUnreadByteOthers` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): UnreadByteOthers (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestUnreadRuneError` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): UnreadRuneError (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestUnreadRuneAtEOF` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): UnreadRuneAtEOF (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReadWriteRune` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): ReadWriteRune (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriteInvalidRune` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): WriteInvalidRune (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReadStringAllocs` | `skipped` | SPEC §4.2: Go testing.AllocsPerRun runtime allocation counter |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriter` | `adapted` | buffered write/flush checks ported via `NewWriter`, `Write`, `WriteByte`, `Flush`, `Buffered` |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterAppend` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): WriterAppend (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriteErrors` | `adapted` | writer error propagation ported via `NewWriterSize`, `WriteString`, `Flush` in go_port_test.ao |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestNewReaderSizeIdempotent` | `skipped` | docs/DIFFERENCES_FROM_GO.md: Aion normalizes buffer size < 16 to 4096 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestNewWriterSizeIdempotent` | `skipped` | docs/DIFFERENCES_FROM_GO.md: Aion normalizes buffer size < 16 to 4096 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriteString` | `adapted` | string-write checks ported via `NewWriter`, `WriteString`, `Flush` in go_port_test.ao |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriteStringStringWriter` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): WriteStringStringWriter (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestBufferFull` | `skipped` | docs/DIFFERENCES_FROM_GO.md: Aion Peek/ReadBytes grows buffer instead of ErrBufferFull |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestPeek` | `adapted` | peek & error checks ported via `NewReader`, `Peek` (differences in docs/DIFFERENCES_FROM_GO.md) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestPeekThenUnreadRune` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): PeekThenUnreadRune (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReadLine` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): ReadLine (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestLineTooLong` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): LineTooLong (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReadAfterLines` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): ReadAfterLines (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReadEmptyBuffer` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): ReadEmptyBuffer (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestLinesAfterRead` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): LinesAfterRead (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReadLineNonNilLineOrError` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): ReadLineNonNilLineOrError (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReadLineNewlines` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): ReadLineNewlines (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReaderWriteTo` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): ReaderWriteTo (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReaderWriteToErrors` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): ReaderWriteToErrors (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReadFrom` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): WriterReadFrom (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReadFromErrors` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): WriterReadFromErrors (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReadFromCounts` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): WriterReadFromCounts (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestNegativeRead` | `skipped` | Aion ReadResult.Data slice has non-negative length (cannot return negative count) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReaderClearError` | `adapted` | transient & data+error delivery ported via `NewReader`, `ReadString`, `Read`, `ReadByte` |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReadFromWhileFull` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): WriterReadFromWhileFull (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReadFromUntilEOF` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): WriterReadFromUntilEOF (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReadFromErrNoProgress` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): WriterReadFromErrNoProgress (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReadFromWithBufferedData` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): WriterReadFromWithBufferedData (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReadZero` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): ReadZero (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReaderReset` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): ReaderReset (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReset` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): WriterReset (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReaderDiscard` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): ReaderDiscard (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReaderSize` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): ReaderSize (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterSize` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): WriterSize (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestPartialReadEOF` | `adapted` | partial-read EOF checks ported via `NewReader`, `Read` in go_port_test.ao |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReadFromMustSetUnderlyingError` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): WriterReadFromMustSetUnderlyingError (Phase 3) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReadFromMustReturnUnderlyingError` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): WriterReadFromMustReturnUnderlyingError (Phase 3) |
| `std/bufio` | `src/bufio/scan_test.go` | `TestSpace` | `skipped` | Go unexported isSpace internal helper test |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanByte` | `adapted` | byte-scanning checks ported via `NewScanner`, `SetMode`, `Scan`, `Text` in go_port_test.ao |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanRune` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): ScanRune (Phase 3) |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanWords` | `adapted` | ASCII & Unicode whitespace word-scanning ported via `NewScanner`, `SetMode`, `Scan`, `Text` |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanLongLines` | `skipped` | docs/DIFFERENCES_FROM_GO.md: Aion Scanner has no 64 KB token cap |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanLineTooLong` | `skipped` | docs/DIFFERENCES_FROM_GO.md: Aion Scanner has no 64 KB token cap |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanLineNoNewline` | `adapted` | EOF line without newline ported via `NewScanner`, `Scan`, `Text` in go_port_test.ao |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanLineReturnButNoNewline` | `adapted` | trailing CR at EOF ported via `NewScanner`, `Scan`, `Text` in go_port_test.ao |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanLineEmptyFinalLine` | `adapted` | empty final line ported via `NewScanner`, `Scan`, `Text` in go_port_test.ao |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanLineEmptyFinalLineWithCR` | `adapted` | empty final CR line ported via `NewScanner`, `Scan`, `Text` in go_port_test.ao |
| `std/bufio` | `src/bufio/scan_test.go` | `TestSplitError` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): SplitError (Phase 3) |
| `std/bufio` | `src/bufio/scan_test.go` | `TestErrAtEOF` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): ErrAtEOF (Phase 3) |
| `std/bufio` | `src/bufio/scan_test.go` | `TestNonEOFWithEmptyRead` | `adapted` | empty non-EOF read checks ported via `NewReader`, `ReadString` in go_port_test.ao |
| `std/bufio` | `src/bufio/scan_test.go` | `TestBadReader` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): BadReader (Phase 3) |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanWordsExcessiveWhiteSpace` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): ScanWordsExcessiveWhiteSpace (Phase 3) |
| `std/bufio` | `src/bufio/scan_test.go` | `TestEmptyTokens` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): EmptyTokens (Phase 3) |
| `std/bufio` | `src/bufio/scan_test.go` | `TestWithNoEmptyTokens` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): WithNoEmptyTokens (Phase 3) |
| `std/bufio` | `src/bufio/scan_test.go` | `TestDontLoopForever` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): DontLoopForever (Phase 3) |
| `std/bufio` | `src/bufio/scan_test.go` | `TestBlankLines` | `adapted` | blank-line checks ported via `NewScanner`, `Scan`, `Text` in go_port_test.ao |
| `std/bufio` | `src/bufio/scan_test.go` | `TestEmptyLinesOK` | `adapted` | empty-line checks ported via `NewScanner`, `Scan`, `Text` in go_port_test.ao |
| `std/bufio` | `src/bufio/scan_test.go` | `TestHugeBuffer` | `skipped` | docs/DIFFERENCES_FROM_GO.md: Aion Scanner has no MaxScanTokenSize / Buffer() cap API |
| `std/bufio` | `src/bufio/scan_test.go` | `TestNegativeEOFReader` | `skipped` | Aion ReadResult.Data slice has non-negative length (cannot return negative count) |
| `std/bufio` | `src/bufio/scan_test.go` | `TestLargeReader` | `deferred` | missing Go bufio API (ReadRune/Unread*/Discard/ReadLine/WriteTo/ReadFrom/Reset/SplitFunc): LargeReader (Phase 3) |
| `std/regexp` | `src/regexp/all_test.go` | `TestGoodCompile` | `adapted` | valid-pattern checks ported via `Compile` in go_port_test.ao |
| `std/regexp` | `src/regexp/all_test.go` | `TestBadCompile` | `adapted` | invalid-pattern checks ported via `Compile` in go_port_test.ao |
| `std/regexp` | `src/regexp/all_test.go` | `TestMatch` | `adapted` | match checks ported via `Match`, `MatchStr` (POSIX longest-match difference in docs/DIFFERENCES_FROM_GO.md) |
| `std/regexp` | `src/regexp/all_test.go` | `TestMatchFunction` | `adapted` | top-level match checks ported via `MatchStr` in go_port_test.ao |
| `std/regexp` | `src/regexp/all_test.go` | `TestCopyMatch` | `skipped` | Go regexp.Regexp.Copy deprecated pointer-aliasing test |
| `std/regexp` | `src/regexp/all_test.go` | `TestReplaceAll` | `skipped` | docs/DIFFERENCES_FROM_GO.md: $1 group expansion is not supported by std/regexp |
| `std/regexp` | `src/regexp/all_test.go` | `TestReplaceAllLiteral` | `adapted` | literal-replace vectors ported via `ReplaceAll` in go_port_test.ao |
| `std/regexp` | `src/regexp/all_test.go` | `TestReplaceAllFunc` | `deferred` | missing Go regexp API (byte-slice Find/Submatch/QuoteMeta/ReplaceAllFunc): ReplaceAllFunc (Phase 3) |
| `std/regexp` | `src/regexp/all_test.go` | `TestQuoteMeta` | `deferred` | missing Go regexp API (byte-slice Find/Submatch/QuoteMeta/ReplaceAllFunc): QuoteMeta (Phase 3) |
| `std/regexp` | `src/regexp/all_test.go` | `TestLiteralPrefix` | `deferred` | missing Go regexp API (byte-slice Find/Submatch/QuoteMeta/ReplaceAllFunc): LiteralPrefix (Phase 3) |
| `std/regexp` | `src/regexp/all_test.go` | `TestSubexp` | `deferred` | missing Go regexp API (byte-slice Find/Submatch/QuoteMeta/ReplaceAllFunc): Subexp (Phase 3) |
| `std/regexp` | `src/regexp/all_test.go` | `TestSplit` | `adapted` | split vectors ported via `Split` in go_port_test.ao |
| `std/regexp` | `src/regexp/all_test.go` | `TestParseAndCompile` | `skipped` | Go regexp/syntax internal AST roundtrip test |
| `std/regexp` | `src/regexp/all_test.go` | `TestOnePassCutoff` | `skipped` | Go internal onePassProg NFA optimization test |
| `std/regexp` | `src/regexp/all_test.go` | `TestSwitchBacktrack` | `skipped` | Go internal backtracking-engine switch test |
| `std/regexp` | `src/regexp/all_test.go` | `TestDeepEqual` | `skipped` | Go reflect.DeepEqual on internal Regexp struct |
| `std/regexp` | `src/regexp/all_test.go` | `TestMinInputLen` | `skipped` | Go internal minInputLen NFA heuristic test |
| `std/regexp` | `src/regexp/all_test.go` | `TestUnmarshalText` | `skipped` | Go encoding.TextUnmarshaler interface test |
| `std/regexp` | `src/regexp/find_test.go` | `TestFind` | `deferred` | missing Go regexp API (byte-slice Find/Submatch/QuoteMeta/ReplaceAllFunc): Find (Phase 3) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindString` | `adapted` | find-string vectors ported via `FindStr` in go_port_test.ao |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindIndex` | `adapted` | find-index vectors ported via `FindIndex` in go_port_test.ao |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindStringIndex` | `adapted` | find-string-index vectors ported via `FindIndex` in go_port_test.ao |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindReaderIndex` | `deferred` | missing Go regexp API (byte-slice Find/Submatch/QuoteMeta/ReplaceAllFunc): FindReaderIndex (Phase 3) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindAll` | `deferred` | missing Go regexp API (byte-slice Find/Submatch/QuoteMeta/ReplaceAllFunc): FindAll (Phase 3) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindAllString` | `adapted` | find-all-string vectors ported via `FindAllStr` in go_port_test.ao |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindAllIndex` | `adapted` | find-all-index vectors ported via `FindAllIndex` in go_port_test.ao |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindAllStringIndex` | `adapted` | find-all-string-index vectors ported via `FindAllIndex` in go_port_test.ao |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindSubmatch` | `deferred` | missing Go regexp API (byte-slice Find/Submatch/QuoteMeta/ReplaceAllFunc): FindSubmatch (Phase 3) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindStringSubmatch` | `deferred` | missing Go regexp API (byte-slice Find/Submatch/QuoteMeta/ReplaceAllFunc): FindStringSubmatch (Phase 3) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindSubmatchIndex` | `deferred` | missing Go regexp API (byte-slice Find/Submatch/QuoteMeta/ReplaceAllFunc): FindSubmatchIndex (Phase 3) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindStringSubmatchIndex` | `deferred` | missing Go regexp API (byte-slice Find/Submatch/QuoteMeta/ReplaceAllFunc): FindStringSubmatchIndex (Phase 3) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindReaderSubmatchIndex` | `deferred` | missing Go regexp API (byte-slice Find/Submatch/QuoteMeta/ReplaceAllFunc): FindReaderSubmatchIndex (Phase 3) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindAllSubmatch` | `deferred` | missing Go regexp API (byte-slice Find/Submatch/QuoteMeta/ReplaceAllFunc): FindAllSubmatch (Phase 3) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindAllStringSubmatch` | `deferred` | missing Go regexp API (byte-slice Find/Submatch/QuoteMeta/ReplaceAllFunc): FindAllStringSubmatch (Phase 3) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindAllSubmatchIndex` | `deferred` | missing Go regexp API (byte-slice Find/Submatch/QuoteMeta/ReplaceAllFunc): FindAllSubmatchIndex (Phase 3) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindAllStringSubmatchIndex` | `deferred` | missing Go regexp API (byte-slice Find/Submatch/QuoteMeta/ReplaceAllFunc): FindAllStringSubmatchIndex (Phase 3) |
| `std/encoding/json` | `src/encoding/json/scanner_test.go` | `TestValid` | `adapted` | RFC 8259 syntax checks ported via `Valid` in go_port_test.ao |
| `std/encoding/json` | `src/encoding/json/scanner_test.go` | `TestCompactAndIndent` | `adapted` | indentation checks ported via `StringifyIndent` in go_port_test.ao |
| `std/encoding/json` | `src/encoding/json/scanner_test.go` | `TestCompactSeparators` | `deferred` | missing Go API: json.Compact / streaming Indent (TestCompactSeparators, Phase 3) |
| `std/encoding/json` | `src/encoding/json/scanner_test.go` | `TestCompactBig` | `deferred` | missing Go API: json.Compact / streaming Indent (TestCompactBig, Phase 3) |
| `std/encoding/json` | `src/encoding/json/scanner_test.go` | `TestIndentBig` | `deferred` | missing Go API: json.Compact / streaming Indent (TestIndentBig, Phase 3) |
| `std/encoding/json` | `src/encoding/json/scanner_test.go` | `TestIndentErrors` | `deferred` | missing Go API: json.Compact / streaming Indent (TestIndentErrors, Phase 3) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestMarshal` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestMarshal) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestMarshalInvalidUTF8` | `adapted` | invalid-UTF-8 checks ported via `Parse`, `Stringify` (difference in docs/DIFFERENCES_FROM_GO.md) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestMarshalNumberZeroVal` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestMarshalNumberZeroVal) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestMarshalEmbeds` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestMarshalEmbeds) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshal` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestUnmarshal) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalMarshal` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestUnmarshalMarshal) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestNumberAccessors` | `adapted` | number parsing checks ported via `Parse`, `AsI64` in go_port_test.ao |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestLargeByteSlice` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestLargeByteSlice) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalInterface` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestUnmarshalInterface) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalPtrPtr` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestUnmarshalPtrPtr) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestEscape` | `adapted` | string-escape vectors ported via `EscapeString` in go_port_test.ao |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestErrorMessageFromMisusedString` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestErrorMessageFromMisusedString) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestRefUnmarshal` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestRefUnmarshal) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestEmptyString` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestEmptyString) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestNullString` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestNullString) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestInterfaceSet` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestInterfaceSet) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalNulls` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestUnmarshalNulls) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestStringKind` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestStringKind) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestByteKind` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestByteKind) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestSliceOfCustomByte` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestSliceOfCustomByte) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalTypeError` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestUnmarshalTypeError) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalSyntax` | `adapted` | malformed-JSON rejection ported via `Parse`, `Valid` in go_port_test.ao |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalUnexported` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestUnmarshalUnexported) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalJSONLiteralError` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestUnmarshalJSONLiteralError) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestSkipArrayObjects` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestSkipArrayObjects) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestPrefilled` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestPrefilled) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestInvalidUnmarshal` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestInvalidUnmarshal) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestInvalidStringOption` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestInvalidStringOption) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalEmbeddedUnexported` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestUnmarshalEmbeddedUnexported) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalErrorAfterMultipleJSON` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestUnmarshalErrorAfterMultipleJSON) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalPanic` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestUnmarshalPanic) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalRecursivePointer` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestUnmarshalRecursivePointer) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalMapWithTextUnmarshalerStringKey` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestUnmarshalMapWithTextUnmarshalerStringKey) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalRescanLiteralMangledUnquote` | `skipped` | docs/GO_PORT.md: Go reflect/any struct Unmarshal/Marshal test (TestUnmarshalRescanLiteralMangledUnquote) refused in Aion |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalMaxDepth` | `adapted` | nesting-depth rejection ported via `Parse` (depth 128 per docs/DIFFERENCES_FROM_GO.md) |
