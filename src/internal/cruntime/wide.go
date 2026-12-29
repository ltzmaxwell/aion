package cruntime

const Wide = `
static __attribute__((unused)) __int128 aion_wide_add(__int128 a, __int128 b) {
    __int128 r;
    if (AION_UNLIKELY(__builtin_add_overflow(a, b, &r))) aion_fail(AION_MSG_STRUCT_INV_TOO_LARGE);
    return r;
}
static __attribute__((unused)) __int128 aion_wide_sub(__int128 a, __int128 b) {
    __int128 r;
    if (AION_UNLIKELY(__builtin_sub_overflow(a, b, &r))) aion_fail(AION_MSG_STRUCT_INV_TOO_LARGE);
    return r;
}
static __attribute__((unused)) __int128 aion_wide_mul(__int128 a, __int128 b) {
    __int128 r;
    if (AION_UNLIKELY(__builtin_mul_overflow(a, b, &r))) aion_fail(AION_MSG_STRUCT_INV_TOO_LARGE);
    return r;
}
static __attribute__((unused)) __int128 aion_wide_div(__int128 a, __int128 b) {
    if (AION_UNLIKELY(b == 0)) aion_fail(AION_MSG_STRUCT_INV_DIV_ZERO);
    return b == -1 ? aion_wide_sub(0, a) : a / b;
}
static __attribute__((unused)) __int128 aion_wide_mod(__int128 a, __int128 b) {
    if (AION_UNLIKELY(b == 0)) aion_fail(AION_MSG_STRUCT_INV_DIV_ZERO);
    return b == -1 ? 0 : a % b;
}
static __attribute__((unused)) __int128 aion_wide_fit(__int128 v, __int128 lo, __int128 hi) {
    if (AION_UNLIKELY(v < lo || v > hi)) aion_fail(AION_MSG_STRUCT_INV_NARROW);
    return v;
}
`
