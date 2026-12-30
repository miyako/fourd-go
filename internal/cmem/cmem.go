// Package cmem tells how much memory C code has allocated. Only tests use it, so
// it does not end up in programs.
package cmem

/*
#include <stdlib.h>
#if defined(__APPLE__)
#  include <malloc/malloc.h>
#elif defined(__GLIBC__)
#  include <malloc.h>
#endif

// Bytes in use, or -1 if this C library does not tell.
static long long cmem_in_use(void)
{
#if defined(__APPLE__)
	malloc_statistics_t s;

	malloc_zone_statistics(NULL, &s);
	return (long long)s.size_in_use;
#elif defined(__GLIBC__) && (__GLIBC__ > 2 || __GLIBC_MINOR__ >= 33)
	struct mallinfo2 m = mallinfo2();

	return (long long)(m.uordblks + m.hblkhd);
#else
	return -1;
#endif
}
*/
import "C"

// InUse returns the number of bytes, or false if the C library does not tell.
func InUse() (bytes int64, ok bool) {
	n := int64(C.cmem_in_use())
	return n, n >= 0
}
