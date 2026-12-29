# Go 1.26.5 Phase 2 Test Inventory

Complete inventory of all 616 `Test*` functions in the 31 Go 1.26.5 test files cited by `docs/GO_PORT_LEDGER.md`.
Verified complete against `runtime.GOROOT()/src` by `TestGoPortInventoryCoversAllGoTests` in `src/go_port_ledger_test.go`.

| Package | Go 1.26.5 test file | Go `Test*` function | Status | Notes / Reason |
| :--- | :--- | :--- | :--- | :--- |
| `std/strings` | `src/strings/strings_test.go` | `TestLines` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strings` | `src/strings/strings_test.go` | `TestIndex` | adapted | core vectors ported in std/strings/go_port_test.ao (covers Index); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strings` | `src/strings/strings_test.go` | `TestLastIndex` | adapted | core vectors ported in std/strings/go_port_test.ao (covers LastIndex, Index); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strings` | `src/strings/strings_test.go` | `TestIndexAny` | adapted | core vectors ported in std/strings/go_port_test.ao (covers IndexAny, Index); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strings` | `src/strings/strings_test.go` | `TestLastIndexAny` | deferred | Phase 3 missing API (LastIndexAny) |
| `std/strings` | `src/strings/strings_test.go` | `TestIndexByte` | adapted | core vectors ported in std/strings/go_port_test.ao (covers IndexByte, Index); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strings` | `src/strings/strings_test.go` | `TestLastIndexByte` | adapted | core vectors ported in std/strings/go_port_test.ao (covers LastIndexByte, LastIndex, IndexByte); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strings` | `src/strings/strings_test.go` | `TestIndexRandom` | adapted | core vectors ported in std/strings/go_port_test.ao (covers Index); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strings` | `src/strings/strings_test.go` | `TestIndexRune` | skipped | Go runtime allocation counter (no testing.AllocsPerRun; Perceus RC checks 0 leaks) |
| `std/strings` | `src/strings/strings_test.go` | `TestSplit` | adapted | core vectors ported in std/strings/go_port_test.ao (covers Split); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strings` | `src/strings/strings_test.go` | `TestSplitAfter` | deferred | Phase 3 missing API (SplitAfter) |
| `std/strings` | `src/strings/strings_test.go` | `TestFields` | adapted | core vectors ported in std/strings/go_port_test.ao (covers Fields); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strings` | `src/strings/strings_test.go` | `TestFieldsFunc` | deferred | Phase 3 missing API (FieldsFunc) |
| `std/strings` | `src/strings/strings_test.go` | `TestMap` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strings` | `src/strings/strings_test.go` | `TestToUpper` | adapted | core vectors ported in std/strings/go_port_test.ao (covers ToUpper); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strings` | `src/strings/strings_test.go` | `TestToLower` | adapted | core vectors ported in std/strings/go_port_test.ao (covers ToLower); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strings` | `src/strings/strings_test.go` | `TestToValidUTF8` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strings` | `src/strings/strings_test.go` | `TestSpecialCase` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strings` | `src/strings/strings_test.go` | `TestTrimSpace` | adapted | core vectors ported in std/strings/go_port_test.ao (covers TrimSpace); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strings` | `src/strings/strings_test.go` | `TestTrim` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strings` | `src/strings/strings_test.go` | `TestTrimFunc` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strings` | `src/strings/strings_test.go` | `TestIndexFunc` | deferred | Phase 3 missing API (IndexFunc) |
| `std/strings` | `src/strings/strings_test.go` | `TestCaseConsistency` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strings` | `src/strings/strings_test.go` | `TestRepeat` | adapted | core vectors ported in std/strings/go_port_test.ao (covers Repeat); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strings` | `src/strings/strings_test.go` | `TestRepeatCatchesOverflow` | adapted | core vectors ported in std/strings/go_port_test.ao (covers Repeat); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strings` | `src/strings/strings_test.go` | `TestRunes` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strings` | `src/strings/strings_test.go` | `TestReadByte` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strings` | `src/strings/strings_test.go` | `TestReadRune` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strings` | `src/strings/strings_test.go` | `TestUnreadRuneError` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strings` | `src/strings/strings_test.go` | `TestReplace` | skipped | Go runtime allocation counter (no testing.AllocsPerRun; Perceus RC checks 0 leaks) |
| `std/strings` | `src/strings/strings_test.go` | `TestTitle` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strings` | `src/strings/strings_test.go` | `TestContains` | adapted | core vectors ported in std/strings/go_port_test.ao (covers Contains); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strings` | `src/strings/strings_test.go` | `TestContainsAny` | deferred | Phase 3 missing API (ContainsAny) |
| `std/strings` | `src/strings/strings_test.go` | `TestContainsRune` | deferred | Phase 3 missing API (ContainsRune) |
| `std/strings` | `src/strings/strings_test.go` | `TestContainsFunc` | adapted | core vectors ported in std/strings/go_port_test.ao (covers Contains); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strings` | `src/strings/strings_test.go` | `TestEqualFold` | deferred | Phase 3 missing API (Equal) |
| `std/strings` | `src/strings/strings_test.go` | `TestCount` | adapted | core vectors ported in std/strings/go_port_test.ao (covers Count); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strings` | `src/strings/strings_test.go` | `TestCut` | adapted | core vectors ported in std/strings/go_port_test.ao (covers Cut); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strings` | `src/strings/strings_test.go` | `TestCutPrefix` | adapted | core vectors ported in std/strings/go_port_test.ao (covers CutPrefix, Cut); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strings` | `src/strings/strings_test.go` | `TestCutSuffix` | adapted | core vectors ported in std/strings/go_port_test.ao (covers CutSuffix, Cut); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strconv` | `src/internal/strconv/atob_test.go` | `TestParseBool` | adapted | core vectors ported in std/strconv/go_port_test.ao (covers ParseBool); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strconv` | `src/internal/strconv/atob_test.go` | `TestFormatBool` | adapted | core vectors ported in std/strconv/go_port_test.ao (covers FormatBool); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strconv` | `src/internal/strconv/atob_test.go` | `TestAppendBool` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseUint32` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseUint64` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseUint64Base` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseInt32` | adapted | core vectors ported in std/strconv/go_port_test.ao (covers ParseInt); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseInt64` | adapted | core vectors ported in std/strconv/go_port_test.ao (covers ParseInt); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseInt64Base` | adapted | core vectors ported in std/strconv/go_port_test.ao (covers ParseInt); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseUint` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseInt` | adapted | core vectors ported in std/strconv/go_port_test.ao (covers ParseInt); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestAtoi` | adapted | core vectors ported in std/strconv/go_port_test.ao (covers Atoi); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseIntBitSize` | adapted | core vectors ported in std/strconv/go_port_test.ao (covers ParseInt); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseUintBitSize` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseIntBase` | adapted | core vectors ported in std/strconv/go_port_test.ao (covers ParseInt); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strconv` | `src/internal/strconv/atoi_test.go` | `TestParseUintBase` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strconv` | `src/internal/strconv/itoa_test.go` | `TestItoa` | adapted | core vectors ported in std/strconv/go_port_test.ao (covers Itoa); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strconv` | `src/internal/strconv/itoa_test.go` | `TestUitoa` | adapted | core vectors ported in std/strconv/go_port_test.ao (covers Itoa); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strconv` | `src/internal/strconv/itoa_test.go` | `TestFormatUintVarlen` | adapted | core vectors ported in std/strconv/go_port_test.ao (covers FormatUint); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strconv` | `src/internal/strconv/atof_test.go` | `TestParseFloatPrefix` | adapted | core vectors ported in std/strconv/go_port_test.ao (covers ParseFloat); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strconv` | `src/internal/strconv/atof_test.go` | `TestAtof` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strconv` | `src/internal/strconv/atof_test.go` | `TestAtofSlow` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strconv` | `src/internal/strconv/atof_test.go` | `TestAtofRandom` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strconv` | `src/internal/strconv/atof_test.go` | `TestRoundTrip` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strconv` | `src/internal/strconv/atof_test.go` | `TestRoundTrip32` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strconv` | `src/internal/strconv/atof_test.go` | `TestParseFloatIncorrectBitSize` | adapted | core vectors ported in std/strconv/go_port_test.ao (covers ParseFloat); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strconv` | `src/internal/strconv/ftoa_test.go` | `TestFtoa` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strconv` | `src/internal/strconv/ftoa_test.go` | `TestFtoaPowersOfTwo` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strconv` | `src/internal/strconv/ftoa_test.go` | `TestFtoaRandom` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strconv` | `src/internal/strconv/ftoa_test.go` | `TestFormatFloatInvalidBitSize` | adapted | core vectors ported in std/strconv/go_port_test.ao (covers FormatFloat); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strconv` | `src/strconv/quote_test.go` | `TestIsPrint` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strconv` | `src/strconv/quote_test.go` | `TestIsGraphic` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/strconv` | `src/strconv/quote_test.go` | `TestQuote` | adapted | core vectors ported in std/strconv/go_port_test.ao (covers Quote); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strconv` | `src/strconv/quote_test.go` | `TestQuoteToASCII` | deferred | Phase 3 missing API (QuoteToASCII) |
| `std/strconv` | `src/strconv/quote_test.go` | `TestQuoteToGraphic` | adapted | core vectors ported in std/strconv/go_port_test.ao (covers Quote); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strconv` | `src/strconv/quote_test.go` | `TestQuoteRune` | deferred | Phase 3 missing API (QuoteRune) |
| `std/strconv` | `src/strconv/quote_test.go` | `TestQuoteRuneToASCII` | deferred | Phase 3 missing API (QuoteRune) |
| `std/strconv` | `src/strconv/quote_test.go` | `TestQuoteRuneToGraphic` | deferred | Phase 3 missing API (QuoteRune) |
| `std/strconv` | `src/strconv/quote_test.go` | `TestCanBackquote` | deferred | Phase 3 missing API (CanBackquote) |
| `std/strconv` | `src/strconv/quote_test.go` | `TestUnquote` | adapted | core vectors ported in std/strconv/go_port_test.ao (covers Unquote, Quote); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/strconv` | `src/strconv/quote_test.go` | `TestUnquoteInvalidUTF8` | adapted | core vectors ported in std/strconv/go_port_test.ao (covers Unquote, Quote); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestConstants` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestFullRune` | adapted | core vectors ported in std/utf8/go_port_test.ao (covers FullRune); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestEncodeRune` | adapted | core vectors ported in std/utf8/go_port_test.ao (covers EncodeRune); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestAppendRune` | deferred | Phase 3 missing API (Append) |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestDecodeRune` | adapted | core vectors ported in std/utf8/go_port_test.ao (covers DecodeRune); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestDecodeSurrogateRune` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestSequencing` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestRuntimeConversion` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestDecodeInvalidSequence` | adapted | core vectors ported in std/utf8/go_port_test.ao (covers Valid); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestNegativeRune` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestRuneCount` | adapted | core vectors ported in std/utf8/go_port_test.ao (covers RuneCount); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestRuneCountNonASCIIAllocation` | skipped | Go runtime allocation counter (no testing.AllocsPerRun; Perceus RC checks 0 leaks) |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestRuneLen` | adapted | core vectors ported in std/utf8/go_port_test.ao (covers RuneLen); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestValid` | adapted | core vectors ported in std/utf8/go_port_test.ao (covers Valid); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/utf8` | `src/unicode/utf8/utf8_test.go` | `TestValidRune` | adapted | core vectors ported in std/utf8/go_port_test.ao (covers ValidRune, Valid); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/unicode` | `src/unicode/digit_test.go` | `TestDigit` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/unicode` | `src/unicode/digit_test.go` | `TestDigitOptimization` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/unicode` | `src/unicode/letter_test.go` | `TestIsLetter` | adapted | core vectors ported in std/unicode/go_port_test.ao (covers IsLetter); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/unicode` | `src/unicode/letter_test.go` | `TestIsUpper` | adapted | core vectors ported in std/unicode/go_port_test.ao (covers IsUpper); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/unicode` | `src/unicode/letter_test.go` | `TestTo` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/unicode` | `src/unicode/letter_test.go` | `TestToUpperCase` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/unicode` | `src/unicode/letter_test.go` | `TestToLowerCase` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/unicode` | `src/unicode/letter_test.go` | `TestToTitleCase` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/unicode` | `src/unicode/letter_test.go` | `TestIsSpace` | adapted | core vectors ported in std/unicode/go_port_test.ao (covers IsSpace); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/unicode` | `src/unicode/letter_test.go` | `TestLetterOptimizations` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/unicode` | `src/unicode/letter_test.go` | `TestTurkishCase` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/unicode` | `src/unicode/letter_test.go` | `TestSimpleFold` | adapted | core vectors ported in std/unicode/go_port_test.ao (covers Fold); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/unicode` | `src/unicode/letter_test.go` | `TestCalibrate` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/unicode` | `src/unicode/letter_test.go` | `TestLatinOffset` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/unicode` | `src/unicode/letter_test.go` | `TestSpecialCaseNoMapping` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/unicode` | `src/unicode/letter_test.go` | `TestNegativeRune` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestIsControlLatin1` | adapted | core vectors ported in std/unicode/go_port_test.ao (covers IsControl); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestIsLetterLatin1` | adapted | core vectors ported in std/unicode/go_port_test.ao (covers IsLetter); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestIsUpperLatin1` | adapted | core vectors ported in std/unicode/go_port_test.ao (covers IsUpper); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestIsLowerLatin1` | adapted | core vectors ported in std/unicode/go_port_test.ao (covers IsLower); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestNumberLatin1` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestIsPrintLatin1` | adapted | core vectors ported in std/unicode/go_port_test.ao (covers IsPrint); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestIsGraphicLatin1` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestIsPunctLatin1` | adapted | core vectors ported in std/unicode/go_port_test.ao (covers IsPunct); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestIsSpaceLatin1` | adapted | core vectors ported in std/unicode/go_port_test.ao (covers IsSpace); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/unicode` | `src/unicode/graphic_test.go` | `TestIsSymbolLatin1` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/path` | `src/path/path_test.go` | `TestClean` | adapted | core vectors ported in std/path/go_port_test.ao (covers Clean); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/path` | `src/path/path_test.go` | `TestCleanMallocs` | skipped | Go runtime allocation counter (no testing.AllocsPerRun; Perceus RC checks 0 leaks) |
| `std/path` | `src/path/path_test.go` | `TestSplit` | adapted | core vectors ported in std/path/go_port_test.ao (covers Split); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/path` | `src/path/path_test.go` | `TestJoin` | adapted | core vectors ported in std/path/go_port_test.ao (covers Join); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/path` | `src/path/path_test.go` | `TestExt` | adapted | core vectors ported in std/path/go_port_test.ao (covers Ext); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/path` | `src/path/path_test.go` | `TestBase` | adapted | core vectors ported in std/path/go_port_test.ao (covers Base); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/path` | `src/path/path_test.go` | `TestDir` | adapted | core vectors ported in std/path/go_port_test.ao (covers Dir); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/path` | `src/path/path_test.go` | `TestIsAbs` | adapted | core vectors ported in std/path/go_port_test.ao (covers IsAbs); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/path` | `src/path/match_test.go` | `TestMatch` | adapted | core vectors ported in std/path/go_port_test.ao (covers Match); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/sort` | `src/sort/sort_test.go` | `TestSortIntSlice` | deferred | Phase 3 missing API (Slice) |
| `std/sort` | `src/sort/sort_test.go` | `TestSortFloat64Slice` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/sort_test.go` | `TestSortFloat64sCompareSlicesSort` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/sort_test.go` | `TestSortStringSlice` | deferred | Phase 3 missing API (Slice) |
| `std/sort` | `src/sort/sort_test.go` | `TestInts` | adapted | core vectors ported in std/sort/go_port_test.ao (covers Ints); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/sort` | `src/sort/sort_test.go` | `TestFloat64s` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/sort_test.go` | `TestStrings` | adapted | core vectors ported in std/sort/go_port_test.ao (covers Strings); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/sort` | `src/sort/sort_test.go` | `TestSlice` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/sort_test.go` | `TestSortLarge_Random` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/sort_test.go` | `TestReverseSortIntSlice` | deferred | Phase 3 missing API (Slice) |
| `std/sort` | `src/sort/sort_test.go` | `TestBreakPatterns` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/sort_test.go` | `TestReverseRange` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/sort_test.go` | `TestNonDeterministicComparison` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/sort_test.go` | `TestSortBM` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/sort_test.go` | `TestHeapsortBM` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/sort_test.go` | `TestStableBM` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/sort_test.go` | `TestAdversary` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/sort_test.go` | `TestStableInts` | deferred | Phase 3 missing API (Stable) |
| `std/sort` | `src/sort/sort_test.go` | `TestStability` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/sort_test.go` | `TestCountStableOps` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/sort_test.go` | `TestCountSortOps` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/search_test.go` | `TestSearch` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/search_test.go` | `TestFind` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/search_test.go` | `TestSearchEfficiency` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/search_test.go` | `TestSearchWrappers` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/search_test.go` | `TestSearchWrappersDontAlloc` | skipped | Go runtime allocation counter (no testing.AllocsPerRun; Perceus RC checks 0 leaks) |
| `std/sort` | `src/sort/search_test.go` | `TestSearchExhaustive` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/sort` | `src/sort/search_test.go` | `TestFindExhaustive` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestEqual` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestEqualFunc` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestCompare` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestCompareFunc` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestIndex` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestIndexFunc` | adapted | core vectors ported in std/slices/go_port_test.ao (covers IndexFunc); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/slices` | `src/slices/slices_test.go` | `TestContains` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestContainsFunc` | adapted | core vectors ported in std/slices/go_port_test.ao (covers ContainsFunc); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/slices` | `src/slices/slices_test.go` | `TestInsert` | skipped | Go runtime allocation counter (no testing.AllocsPerRun; Perceus RC checks 0 leaks) |
| `std/slices` | `src/slices/slices_test.go` | `TestInsertOverlap` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestInsertPanics` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestDelete` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestDeleteFunc` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestDeletePanics` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestDeleteClearTail` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestDeleteFuncClearTail` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestClone` | adapted | core vectors ported in std/slices/go_port_test.ao (covers Clone); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/slices` | `src/slices/slices_test.go` | `TestCompact` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestCompactFunc` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestCompactClearTail` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestCompactFuncClearTail` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestGrow` | skipped | Go runtime allocation counter (no testing.AllocsPerRun; Perceus RC checks 0 leaks) |
| `std/slices` | `src/slices/slices_test.go` | `TestClip` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestReverse` | adapted | core vectors ported in std/slices/go_port_test.ao (covers Reverse); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/slices` | `src/slices/slices_test.go` | `TestReplace` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestReplacePanics` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestReplaceGrow` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestReplaceClearTail` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestReplaceOverlap` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestReplaceEndClearTail` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestInsertGrowthRate` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestReplaceGrowthRate` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestInference` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestConcat` | skipped | Go runtime allocation counter (no testing.AllocsPerRun; Perceus RC checks 0 leaks) |
| `std/slices` | `src/slices/slices_test.go` | `TestConcat_too_large` | adapted | core vectors ported in std/slices/go_port_test.ao (covers Concat); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/slices` | `src/slices/slices_test.go` | `TestRepeat` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestRepeatPanics` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestIssue68488` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/slices_test.go` | `TestNilness` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/sort_test.go` | `TestSortIntSlice` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/sort_test.go` | `TestSortFuncIntSlice` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/sort_test.go` | `TestSortFloat64Slice` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/sort_test.go` | `TestSortStringSlice` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/sort_test.go` | `TestSortLarge_Random` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/sort_test.go` | `TestStability` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/sort_test.go` | `TestMinMax` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/sort_test.go` | `TestMinMaxNaNs` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/sort_test.go` | `TestMinMaxPanics` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/sort_test.go` | `TestBinarySearch` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/sort_test.go` | `TestBinarySearchInts` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/sort_test.go` | `TestBinarySearchFloats` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/slices` | `src/slices/sort_test.go` | `TestBinarySearchFunc` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/maps` | `src/maps/maps_test.go` | `TestEqual` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/maps` | `src/maps/maps_test.go` | `TestEqualFunc` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/maps` | `src/maps/maps_test.go` | `TestClone` | adapted | core vectors ported in std/maps/go_port_test.ao (covers Clone); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/maps` | `src/maps/maps_test.go` | `TestCloneNil` | adapted | core vectors ported in std/maps/go_port_test.ao (covers Clone); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/maps` | `src/maps/maps_test.go` | `TestCopy` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/maps` | `src/maps/maps_test.go` | `TestDeleteFunc` | deferred | Phase 3 missing API (Delete) |
| `std/maps` | `src/maps/maps_test.go` | `TestCloneWithDelete` | deferred | Phase 3 missing API (Delete) |
| `std/maps` | `src/maps/maps_test.go` | `TestCloneWithMapAssign` | deferred | Phase 3 missing API (Map) |
| `std/maps` | `src/maps/maps_test.go` | `TestCloneLarge` | adapted | core vectors ported in std/maps/go_port_test.ao (covers Clone); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestLines` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestEqual` | skipped | Go runtime allocation counter (no testing.AllocsPerRun; Perceus RC checks 0 leaks) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestEqualExhaustive` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Equal); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestNotEqual` | skipped | Go runtime allocation counter (no testing.AllocsPerRun; Perceus RC checks 0 leaks) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestIndex` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Index); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestLastIndex` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Index); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestIndexAny` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Index); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestLastIndexAny` | deferred | Phase 3 missing API (LastIndexAny) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestIndexByte` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers IndexByte, Index); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestLastIndexByte` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers LastIndexByte, IndexByte, Index); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestIndexByteBig` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers IndexByte, Index); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestIndexByteSmall` | deferred | Phase 3 missing API (All) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestIndexRune` | skipped | Go runtime allocation counter (no testing.AllocsPerRun; Perceus RC checks 0 leaks) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestCountByte` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Count); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestCountByteNoMatch` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Count); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestSplit` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Split); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestSplitAfter` | deferred | Phase 3 missing API (SplitAfter) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestFields` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestFieldsFunc` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestMap` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestToUpper` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers ToUpper); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestToLower` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers ToLower); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestToValidUTF8` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestTrimSpace` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers TrimSpace); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestRepeat` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Repeat); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestRepeatCatchesOverflow` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Repeat); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestRunes` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestTrim` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestTrimFunc` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestIndexFunc` | deferred | Phase 3 missing API (IndexFunc) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestReplace` | skipped | Go runtime allocation counter (no testing.AllocsPerRun; Perceus RC checks 0 leaks) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestTitle` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestToTitle` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestEqualFold` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Equal); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestCut` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestCutPrefix` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestCutSuffix` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestBufferGrowNegative` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestBufferTruncateNegative` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestBufferTruncateOutOfRange` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestContains` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Contains); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestContainsAny` | deferred | Phase 3 missing API (ContainsAny) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestContainsRune` | deferred | Phase 3 missing API (ContainsRune) |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestContainsFunc` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Contains); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/bytes_test.go` | `TestClone` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Clone); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestNewBuffer` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers NewBuffer); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestNewBufferShallow` | skipped | Go runtime allocation counter (no testing.AllocsPerRun; Perceus RC checks 0 leaks) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestNewBufferString` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers NewBufferString, NewBuffer); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestBasicOperations` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestLargeStringWrites` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Write); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestLargeByteWrites` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Write); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestLargeStringReads` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestLargeByteReads` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestMixedReadsAndWrites` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Write, Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestCapWithPreallocatedSlice` | skipped | Go runtime allocation counter (no testing.AllocsPerRun; Perceus RC checks 0 leaks) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestCapWithSliceAndWrittenData` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestNil` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestReadFrom` | deferred | Phase 3 missing API (ReadFrom) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestReadFromPanicReader` | deferred | Phase 3 missing API (ReadFrom) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestReadFromNegativeReader` | deferred | Phase 3 missing API (ReadFrom) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestWriteTo` | deferred | Phase 3 missing API (WriteTo) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestWriteAppend` | skipped | Go runtime allocation counter (no testing.AllocsPerRun; Perceus RC checks 0 leaks) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestRuneIO` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestWriteInvalidRune` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Write); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestNext` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestReadBytes` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers ReadByte, Bytes, Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestReadString` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestPeek` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestGrow` | skipped | Go runtime allocation counter (no testing.AllocsPerRun; Perceus RC checks 0 leaks) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestGrowOverflow` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestReadEmptyAtEOF` | adapted | core vectors ported in std/bytes/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestUnreadByte` | deferred | Phase 3 missing API (Unread) |
| `std/bytes` | `src/bytes/buffer_test.go` | `TestBufferGrowth` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestEncode` | adapted | core vectors ported in std/base64/go_port_test.ao (covers Encode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestEncoder` | adapted | core vectors ported in std/base64/go_port_test.ao (covers Encode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestEncoderBuffering` | adapted | core vectors ported in std/base64/go_port_test.ao (covers Encode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecode` | adapted | core vectors ported in std/base64/go_port_test.ao (covers Decode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecoder` | adapted | core vectors ported in std/base64/go_port_test.ao (covers Decode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecoderBuffering` | adapted | core vectors ported in std/base64/go_port_test.ao (covers Decode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecodeCorrupt` | adapted | core vectors ported in std/base64/go_port_test.ao (covers Decode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecodeBounds` | adapted | core vectors ported in std/base64/go_port_test.ao (covers Decode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestEncodedLen` | adapted | core vectors ported in std/base64/go_port_test.ao (covers EncodedLen, Encode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecodedLen` | adapted | core vectors ported in std/base64/go_port_test.ao (covers Decode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestBig` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestNewLineCharacters` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecoderIssue3577` | adapted | core vectors ported in std/base64/go_port_test.ao (covers Decode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecoderIssue4779` | adapted | core vectors ported in std/base64/go_port_test.ao (covers Decode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecoderIssue7733` | adapted | core vectors ported in std/base64/go_port_test.ao (covers Decode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecoderIssue15656` | adapted | core vectors ported in std/base64/go_port_test.ao (covers Decode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/base64` | `src/encoding/base64/base64_test.go` | `TestDecoderRaw` | adapted | core vectors ported in std/base64/go_port_test.ao (covers Decode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestEncode` | adapted | core vectors ported in std/hex/go_port_test.ao (covers Encode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestDecode` | adapted | core vectors ported in std/hex/go_port_test.ao (covers Decode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestEncodeToString` | adapted | core vectors ported in std/hex/go_port_test.ao (covers Encode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestDecodeString` | adapted | core vectors ported in std/hex/go_port_test.ao (covers Decode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestDecodeErr` | adapted | core vectors ported in std/hex/go_port_test.ao (covers Decode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestDecodeStringErr` | adapted | core vectors ported in std/hex/go_port_test.ao (covers Decode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestEncoderDecoder` | adapted | core vectors ported in std/hex/go_port_test.ao (covers Encode, Decode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestDecoderErr` | adapted | core vectors ported in std/hex/go_port_test.ao (covers Decode); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestDumper` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestDumper_doubleclose` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestDumper_earlyclose` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/hex` | `src/encoding/hex/hex_test.go` | `TestDump` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/url` | `src/net/url/url_test.go` | `TestParse` | adapted | core vectors ported in std/url/go_port_test.ao (covers Parse); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/url` | `src/net/url/url_test.go` | `TestParseRequestURI` | deferred | Phase 3 missing API (RequestURI) |
| `std/url` | `src/net/url/url_test.go` | `TestURLString` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/url` | `src/net/url/url_test.go` | `TestURLRedacted` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/url` | `src/net/url/url_test.go` | `TestUnescape` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/url` | `src/net/url/url_test.go` | `TestQueryEscape` | adapted | core vectors ported in std/url/go_port_test.ao (covers QueryEscape); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/url` | `src/net/url/url_test.go` | `TestPathEscape` | adapted | core vectors ported in std/url/go_port_test.ao (covers PathEscape); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/url` | `src/net/url/url_test.go` | `TestEncodeQuery` | adapted | core vectors ported in std/url/go_port_test.ao (covers EncodeQuery); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/url` | `src/net/url/url_test.go` | `TestResolvePath` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/url` | `src/net/url/url_test.go` | `TestResolveReference` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/url` | `src/net/url/url_test.go` | `TestQueryValues` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/url` | `src/net/url/url_test.go` | `TestParseQuery` | adapted | core vectors ported in std/url/go_port_test.ao (covers ParseQuery, Parse); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/url` | `src/net/url/url_test.go` | `TestParseQueryLimits` | adapted | core vectors ported in std/url/go_port_test.ao (covers ParseQuery, Parse); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/url` | `src/net/url/url_test.go` | `TestRequestURI` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/url` | `src/net/url/url_test.go` | `TestParseFailure` | adapted | core vectors ported in std/url/go_port_test.ao (covers Parse); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/url` | `src/net/url/url_test.go` | `TestParseErrors` | adapted | core vectors ported in std/url/go_port_test.ao (covers Parse); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/url` | `src/net/url/url_test.go` | `TestStarRequest` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/url` | `src/net/url/url_test.go` | `TestShouldEscape` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/url` | `src/net/url/url_test.go` | `TestURLErrorImplementsNetError` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/url` | `src/net/url/url_test.go` | `TestURLHostnameAndPort` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/url` | `src/net/url/url_test.go` | `TestJSON` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/url` | `src/net/url/url_test.go` | `TestGob` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/url` | `src/net/url/url_test.go` | `TestNilUser` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/url` | `src/net/url/url_test.go` | `TestInvalidUserPassword` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/url` | `src/net/url/url_test.go` | `TestRejectControlCharacters` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/url` | `src/net/url/url_test.go` | `TestJoinPath` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/url` | `src/net/url/url_test.go` | `TestParseStrictIpv6` | adapted | core vectors ported in std/url/go_port_test.ao (covers Parse); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestNaN` | adapted | core/special-value vectors ported in go_port_test.ao; Go-spelled aliases & bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestAcos` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestAcosh` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestAsin` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestAsinh` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestAtan` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestAtanh` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestAtan2` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestCbrt` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestCeil` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestCopysign` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestCos` | adapted | core/special-value vectors ported in go_port_test.ao; Go-spelled aliases & bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestCosh` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestErf` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestErfc` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestErfinv` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestErfcinv` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestExp` | adapted | core/special-value vectors ported in go_port_test.ao; Go-spelled aliases & bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestExpm1` | adapted | core/special-value vectors ported in go_port_test.ao; Go-spelled aliases & bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestExp2` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestAbs` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestDim` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestFloor` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestMax` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestMin` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestMod` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestFrexp` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestGamma` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestHypot` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestHypotGo` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestIlogb` | adapted | core/special-value vectors ported in go_port_test.ao; Go-spelled aliases & bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestJ0` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestJ1` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestJn` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestLdexp` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestLgamma` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestLog` | adapted | core/special-value vectors ported in go_port_test.ao; Go-spelled aliases & bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestLogb` | adapted | core/special-value vectors ported in go_port_test.ao; Go-spelled aliases & bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestLog10` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestLog1p` | adapted | core/special-value vectors ported in go_port_test.ao; Go-spelled aliases & bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestLog2` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestModf` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestNextafter32` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestNextafter64` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestPow` | adapted | core/special-value vectors ported in go_port_test.ao; Go-spelled aliases & bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestPow10` | adapted | core/special-value vectors ported in go_port_test.ao; Go-spelled aliases & bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestRemainder` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestRound` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestRoundToEven` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestSignbit` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestSin` | adapted | core/special-value vectors ported in go_port_test.ao; Go-spelled aliases & bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestSincos` | adapted | core/special-value vectors ported in go_port_test.ao; Go-spelled aliases & bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestSinh` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestSqrt` | adapted | core/special-value vectors ported in go_port_test.ao; Go-spelled aliases & bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestTan` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestTanh` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestTrunc` | adapted | core/special-value vectors ported in go_port_test.ao; full float bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestY0` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestY1` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestYn` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestFMA` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestFMANegativeArgs` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestLargeCos` | adapted | core/special-value vectors ported in go_port_test.ao; Go-spelled aliases & bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestLargeSin` | adapted | core/special-value vectors ported in go_port_test.ao; Go-spelled aliases & bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestLargeSincos` | adapted | core/special-value vectors ported in go_port_test.ao; Go-spelled aliases & bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestLargeTan` | adapted | core/special-value vectors ported in go_port_test.ao; Go-spelled aliases & bulk tables deferred to Phase 3 |
| `std/math` | `src/math/all_test.go` | `TestTrigReduce` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestFloatMinMax` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestFloatMinima` | deferred | Phase 3 missing std/math API |
| `std/math` | `src/math/all_test.go` | `TestFloat32Sqrt` | adapted | core/special-value vectors ported in go_port_test.ao; Go-spelled aliases & bulk tables deferred to Phase 3 |
| `std/io` | `src/io/io_test.go` | `TestCopy` | adapted | core vectors ported in std/io/go_port_test.ao (covers Copy); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/io` | `src/io/io_test.go` | `TestCopyNegative` | adapted | core vectors ported in std/io/go_port_test.ao (covers CopyN, Copy); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/io` | `src/io/io_test.go` | `TestCopyBuffer` | deferred | Phase 3 missing API (CopyBuffer) |
| `std/io` | `src/io/io_test.go` | `TestCopyBufferNil` | deferred | Phase 3 missing API (CopyBuffer) |
| `std/io` | `src/io/io_test.go` | `TestCopyReadFrom` | deferred | Phase 3 missing API (ReadFrom) |
| `std/io` | `src/io/io_test.go` | `TestCopyWriteTo` | deferred | Phase 3 missing API (WriteTo) |
| `std/io` | `src/io/io_test.go` | `TestCopyPriority` | adapted | core vectors ported in std/io/go_port_test.ao (covers Copy); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/io` | `src/io/io_test.go` | `TestCopyReadErrWriteErr` | adapted | core vectors ported in std/io/go_port_test.ao (covers Write, Copy, Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/io` | `src/io/io_test.go` | `TestCopyN` | adapted | core vectors ported in std/io/go_port_test.ao (covers CopyN, Copy); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/io` | `src/io/io_test.go` | `TestCopyNReadFrom` | deferred | Phase 3 missing API (ReadFrom) |
| `std/io` | `src/io/io_test.go` | `TestCopyNWriteTo` | deferred | Phase 3 missing API (WriteTo) |
| `std/io` | `src/io/io_test.go` | `TestCopyNEOF` | adapted | core vectors ported in std/io/go_port_test.ao (covers CopyN, Copy); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/io` | `src/io/io_test.go` | `TestReadAtLeast` | deferred | Phase 3 missing API (ReadAtLeast) |
| `std/io` | `src/io/io_test.go` | `TestReadAtLeastWithDataAndEOF` | deferred | Phase 3 missing API (ReadAtLeast) |
| `std/io` | `src/io/io_test.go` | `TestReadAtLeastWithDataAndError` | deferred | Phase 3 missing API (ReadAtLeast) |
| `std/io` | `src/io/io_test.go` | `TestTeeReader` | adapted | core vectors ported in std/io/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/io` | `src/io/io_test.go` | `TestSectionReader_ReadAt` | deferred | Phase 3 missing API (SectionReader) |
| `std/io` | `src/io/io_test.go` | `TestSectionReader_Seek` | deferred | Phase 3 missing API (SectionReader) |
| `std/io` | `src/io/io_test.go` | `TestSectionReader_Size` | deferred | Phase 3 missing API (SectionReader) |
| `std/io` | `src/io/io_test.go` | `TestSectionReader_Max` | deferred | Phase 3 missing API (Max) |
| `std/io` | `src/io/io_test.go` | `TestCopyLargeWriter` | adapted | core vectors ported in std/io/go_port_test.ao (covers Write, Copy); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/io` | `src/io/io_test.go` | `TestNopCloserWriterToForwarding` | adapted | core vectors ported in std/io/go_port_test.ao (covers Write); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/io` | `src/io/io_test.go` | `TestOffsetWriter_Seek` | deferred | Phase 3 missing API (OffsetWriter) |
| `std/io` | `src/io/io_test.go` | `TestOffsetWriter_WriteAt` | deferred | Phase 3 missing API (OffsetWriter) |
| `std/io` | `src/io/io_test.go` | `TestWriteAt_PositionPriorToBase` | adapted | core vectors ported in std/io/go_port_test.ao (covers Write); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/io` | `src/io/io_test.go` | `TestOffsetWriter_Write` | deferred | Phase 3 missing API (OffsetWriter) |
| `std/io` | `src/io/multi_test.go` | `TestMultiReader` | deferred | Phase 3 missing API (MultiReader) |
| `std/io` | `src/io/multi_test.go` | `TestMultiReaderAsWriterTo` | deferred | Phase 3 missing API (MultiReader) |
| `std/io` | `src/io/multi_test.go` | `TestMultiWriter` | adapted | core vectors ported in std/io/go_port_test.ao (covers Write); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/io` | `src/io/multi_test.go` | `TestMultiWriter_String` | adapted | core vectors ported in std/io/go_port_test.ao (covers Write); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/io` | `src/io/multi_test.go` | `TestMultiWriter_WriteStringSingleAlloc` | skipped | Go runtime allocation counter (no testing.AllocsPerRun; Perceus RC checks 0 leaks) |
| `std/io` | `src/io/multi_test.go` | `TestMultiWriter_StringCheckCall` | deferred | Phase 3 missing API (All) |
| `std/io` | `src/io/multi_test.go` | `TestMultiWriterSingleChainFlatten` | adapted | core vectors ported in std/io/go_port_test.ao (covers Write); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/io` | `src/io/multi_test.go` | `TestMultiWriterError` | adapted | core vectors ported in std/io/go_port_test.ao (covers Write); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/io` | `src/io/multi_test.go` | `TestMultiReaderCopy` | deferred | Phase 3 missing API (MultiReader) |
| `std/io` | `src/io/multi_test.go` | `TestMultiWriterCopy` | adapted | core vectors ported in std/io/go_port_test.ao (covers Write, Copy); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/io` | `src/io/multi_test.go` | `TestMultiReaderFlatten` | deferred | Phase 3 missing API (MultiReader) |
| `std/io` | `src/io/multi_test.go` | `TestMultiReaderSingleByteWithEOF` | deferred | Phase 3 missing API (MultiReader) |
| `std/io` | `src/io/multi_test.go` | `TestMultiReaderFinalEOF` | deferred | Phase 3 missing API (MultiReader) |
| `std/io` | `src/io/multi_test.go` | `TestMultiReaderFreesExhaustedReaders` | deferred | Phase 3 missing API (MultiReader) |
| `std/io` | `src/io/multi_test.go` | `TestInterleavedMultiReader` | deferred | Phase 3 missing API (MultiReader) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReaderSimple` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReader` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestZeroReader` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReadRune` | deferred | Phase 3 missing API (ReadRune) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestUnreadRune` | deferred | Phase 3 missing API (Unread) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestNoUnreadRuneAfterPeek` | deferred | Phase 3 missing API (Unread) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestNoUnreadByteAfterPeek` | deferred | Phase 3 missing API (Unread) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestNoUnreadRuneAfterDiscard` | deferred | Phase 3 missing API (Unread) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestNoUnreadByteAfterDiscard` | deferred | Phase 3 missing API (Unread) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestNoUnreadRuneAfterWriteTo` | deferred | Phase 3 missing API (WriteTo) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestNoUnreadByteAfterWriteTo` | deferred | Phase 3 missing API (WriteTo) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestUnreadByte` | deferred | Phase 3 missing API (Unread) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestUnreadByteMultiple` | deferred | Phase 3 missing API (Unread) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestUnreadByteOthers` | deferred | Phase 3 missing API (Unread) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestUnreadRuneError` | deferred | Phase 3 missing API (Unread) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestUnreadRuneAtEOF` | deferred | Phase 3 missing API (Unread) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReadWriteRune` | deferred | Phase 3 missing API (WriteRune) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriteInvalidRune` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Write); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReadStringAllocs` | skipped | Go runtime allocation counter (no testing.AllocsPerRun; Perceus RC checks 0 leaks) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriter` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Write); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterAppend` | deferred | Phase 3 missing API (Append) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriteErrors` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Write); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestNewReaderSizeIdempotent` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers NewReaderSize, NewReader, Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestNewWriterSizeIdempotent` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers NewWriterSize, NewWriter, Write); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriteString` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers WriteString, Write); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriteStringStringWriter` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers WriteString, Write); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestBufferFull` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestPeek` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Peek); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestPeekThenUnreadRune` | deferred | Phase 3 missing API (Unread) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReadLine` | deferred | Phase 3 missing API (ReadLine) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestLineTooLong` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReadAfterLines` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReadEmptyBuffer` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestLinesAfterRead` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReadLineNonNilLineOrError` | deferred | Phase 3 missing API (ReadLine) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReadLineNewlines` | deferred | Phase 3 missing API (ReadLine) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReaderWriteTo` | deferred | Phase 3 missing API (WriteTo) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReaderWriteToErrors` | deferred | Phase 3 missing API (WriteTo) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReadFrom` | deferred | Phase 3 missing API (ReadFrom) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReadFromErrors` | deferred | Phase 3 missing API (ReadFrom) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReadFromCounts` | deferred | Phase 3 missing API (ReadFrom) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestNegativeRead` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReaderClearError` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReadFromWhileFull` | deferred | Phase 3 missing API (ReadFrom) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReadFromUntilEOF` | deferred | Phase 3 missing API (ReadFrom) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReadFromErrNoProgress` | deferred | Phase 3 missing API (ReadFrom) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReadFromWithBufferedData` | deferred | Phase 3 missing API (ReadFrom) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReadZero` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReaderReset` | deferred | Phase 3 missing API (Reset) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReset` | deferred | Phase 3 missing API (Reset) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReaderDiscard` | deferred | Phase 3 missing API (Discard) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestReaderSize` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterSize` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Write); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestPartialReadEOF` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReadFromMustSetUnderlyingError` | deferred | Phase 3 missing API (ReadFrom) |
| `std/bufio` | `src/bufio/bufio_test.go` | `TestWriterReadFromMustReturnUnderlyingError` | deferred | Phase 3 missing API (ReadFrom) |
| `std/bufio` | `src/bufio/scan_test.go` | `TestSpace` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanByte` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Scan); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanRune` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Scan); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanWords` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Scan); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanLongLines` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Scan); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanLineTooLong` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Scan); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanLineNoNewline` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Scan); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanLineReturnButNoNewline` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Scan); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanLineEmptyFinalLine` | deferred | Phase 3 missing API (All) |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanLineEmptyFinalLineWithCR` | deferred | Phase 3 missing API (All) |
| `std/bufio` | `src/bufio/scan_test.go` | `TestSplitError` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bufio` | `src/bufio/scan_test.go` | `TestErrAtEOF` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bufio` | `src/bufio/scan_test.go` | `TestNonEOFWithEmptyRead` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/scan_test.go` | `TestBadReader` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/scan_test.go` | `TestScanWordsExcessiveWhiteSpace` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Scan); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/scan_test.go` | `TestEmptyTokens` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bufio` | `src/bufio/scan_test.go` | `TestWithNoEmptyTokens` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bufio` | `src/bufio/scan_test.go` | `TestDontLoopForever` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bufio` | `src/bufio/scan_test.go` | `TestBlankLines` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bufio` | `src/bufio/scan_test.go` | `TestEmptyLinesOK` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bufio` | `src/bufio/scan_test.go` | `TestHugeBuffer` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/bufio` | `src/bufio/scan_test.go` | `TestNegativeEOFReader` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/bufio` | `src/bufio/scan_test.go` | `TestLargeReader` | adapted | core vectors ported in std/bufio/go_port_test.ao (covers Read); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/regexp` | `src/regexp/all_test.go` | `TestGoodCompile` | adapted | core vectors ported in std/regexp/go_port_test.ao (covers Compile); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/regexp` | `src/regexp/all_test.go` | `TestBadCompile` | adapted | core vectors ported in std/regexp/go_port_test.ao (covers Compile); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/regexp` | `src/regexp/all_test.go` | `TestMatch` | adapted | core vectors ported in std/regexp/go_port_test.ao (covers Match); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/regexp` | `src/regexp/all_test.go` | `TestMatchFunction` | adapted | core vectors ported in std/regexp/go_port_test.ao (covers Match); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/regexp` | `src/regexp/all_test.go` | `TestCopyMatch` | deferred | Phase 3 missing API or Decision #1 (docs/GO_PORT.md §5) |
| `std/regexp` | `src/regexp/all_test.go` | `TestReplaceAll` | deferred | Phase 3 missing API (Replace) |
| `std/regexp` | `src/regexp/all_test.go` | `TestReplaceAllLiteral` | deferred | Phase 3 missing API (Replace) |
| `std/regexp` | `src/regexp/all_test.go` | `TestReplaceAllFunc` | deferred | Phase 3 missing API (Replace) |
| `std/regexp` | `src/regexp/all_test.go` | `TestQuoteMeta` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/regexp` | `src/regexp/all_test.go` | `TestLiteralPrefix` | deferred | Phase 3 missing API or Decision #1 (docs/GO_PORT.md §5) |
| `std/regexp` | `src/regexp/all_test.go` | `TestSubexp` | deferred | Phase 3 missing API or Decision #1 (docs/GO_PORT.md §5) |
| `std/regexp` | `src/regexp/all_test.go` | `TestSplit` | adapted | core vectors ported in std/regexp/go_port_test.ao (covers Split); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/regexp` | `src/regexp/all_test.go` | `TestParseAndCompile` | adapted | core vectors ported in std/regexp/go_port_test.ao (covers Compile); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/regexp` | `src/regexp/all_test.go` | `TestOnePassCutoff` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/regexp` | `src/regexp/all_test.go` | `TestSwitchBacktrack` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/regexp` | `src/regexp/all_test.go` | `TestDeepEqual` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/regexp` | `src/regexp/all_test.go` | `TestMinInputLen` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/regexp` | `src/regexp/all_test.go` | `TestUnmarshalText` | deferred | Phase 3 missing API or Decision #1 (docs/GO_PORT.md §5) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFind` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindString` | adapted | core vectors ported in std/regexp/go_port_test.ao (covers FindStr); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindIndex` | adapted | core vectors ported in std/regexp/go_port_test.ao (covers FindIndex); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindStringIndex` | adapted | core vectors ported in std/regexp/go_port_test.ao (covers FindStr); remaining edge cases/bulk tables deferred to Phase 3 |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindReaderIndex` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindAll` | deferred | Phase 3 missing API or Go-internal helper test |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindAllString` | deferred | Phase 3 missing API (All) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindAllIndex` | deferred | Phase 3 missing API (All) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindAllStringIndex` | deferred | Phase 3 missing API (All) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindSubmatch` | deferred | Phase 3 missing API or Decision #1 (docs/GO_PORT.md §5) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindStringSubmatch` | deferred | Phase 3 missing API or Decision #1 (docs/GO_PORT.md §5) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindSubmatchIndex` | deferred | Phase 3 missing API or Decision #1 (docs/GO_PORT.md §5) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindStringSubmatchIndex` | deferred | Phase 3 missing API or Decision #1 (docs/GO_PORT.md §5) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindReaderSubmatchIndex` | deferred | Phase 3 missing API or Decision #1 (docs/GO_PORT.md §5) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindAllSubmatch` | deferred | Phase 3 missing API or Decision #1 (docs/GO_PORT.md §5) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindAllStringSubmatch` | deferred | Phase 3 missing API or Decision #1 (docs/GO_PORT.md §5) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindAllSubmatchIndex` | deferred | Phase 3 missing API or Decision #1 (docs/GO_PORT.md §5) |
| `std/regexp` | `src/regexp/find_test.go` | `TestFindAllStringSubmatchIndex` | deferred | Phase 3 missing API or Decision #1 (docs/GO_PORT.md §5) |
| `std/encoding/json` | `src/encoding/json/scanner_test.go` | `TestValid` | adapted | core RFC 8259 vectors ported in go_port_test.ao (depth 128 & invalid UTF-8 noted in DIFFERENCES_FROM_GO.md) |
| `std/encoding/json` | `src/encoding/json/scanner_test.go` | `TestCompactAndIndent` | adapted | core RFC 8259 vectors ported in go_port_test.ao (depth 128 & invalid UTF-8 noted in DIFFERENCES_FROM_GO.md) |
| `std/encoding/json` | `src/encoding/json/scanner_test.go` | `TestCompactSeparators` | deferred | Phase 3 missing JSON streaming/reflection API |
| `std/encoding/json` | `src/encoding/json/scanner_test.go` | `TestCompactBig` | deferred | Phase 3 missing JSON streaming/reflection API |
| `std/encoding/json` | `src/encoding/json/scanner_test.go` | `TestIndentBig` | adapted | core RFC 8259 vectors ported in go_port_test.ao (depth 128 & invalid UTF-8 noted in DIFFERENCES_FROM_GO.md) |
| `std/encoding/json` | `src/encoding/json/scanner_test.go` | `TestIndentErrors` | adapted | core RFC 8259 vectors ported in go_port_test.ao (depth 128 & invalid UTF-8 noted in DIFFERENCES_FROM_GO.md) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestMarshal` | deferred | Phase 3 missing JSON streaming/reflection API |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestMarshalInvalidUTF8` | adapted | core RFC 8259 vectors ported in go_port_test.ao (depth 128 & invalid UTF-8 noted in DIFFERENCES_FROM_GO.md) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestMarshalNumberZeroVal` | adapted | core RFC 8259 vectors ported in go_port_test.ao (depth 128 & invalid UTF-8 noted in DIFFERENCES_FROM_GO.md) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestMarshalEmbeds` | deferred | Phase 3 missing JSON streaming/reflection API |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshal` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalMarshal` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestNumberAccessors` | adapted | core RFC 8259 vectors ported in go_port_test.ao (depth 128 & invalid UTF-8 noted in DIFFERENCES_FROM_GO.md) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestLargeByteSlice` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalInterface` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalPtrPtr` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestEscape` | adapted | core RFC 8259 vectors ported in go_port_test.ao (depth 128 & invalid UTF-8 noted in DIFFERENCES_FROM_GO.md) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestErrorMessageFromMisusedString` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestRefUnmarshal` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestEmptyString` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestNullString` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestInterfaceSet` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalNulls` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestStringKind` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestByteKind` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestSliceOfCustomByte` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalTypeError` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalSyntax` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalUnexported` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalJSONLiteralError` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestSkipArrayObjects` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestPrefilled` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestInvalidUnmarshal` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestInvalidStringOption` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalEmbeddedUnexported` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalErrorAfterMultipleJSON` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalPanic` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalRecursivePointer` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalMapWithTextUnmarshalerStringKey` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalRescanLiteralMangledUnquote` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
| `std/encoding/json` | `src/encoding/json/decode_test.go` | `TestUnmarshalMaxDepth` | skipped | Go reflection struct Unmarshal/Marshal refused in Aion (docs/GO_PORT.md §1) |
