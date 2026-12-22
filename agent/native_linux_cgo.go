//go:build linux && cgo

package agent

/*
#define _GNU_SOURCE
#include <dlfcn.h>
#include <link.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

#cgo LDFLAGS: -ldl

typedef void (*void_fn)(void);
typedef int  (*int_fn)(void);
typedef void (*set_filename_fn)(const char *);

#define MAX_NATIVE_HOOKS 64

typedef struct {
    void *seen_gcov_dump[MAX_NATIVE_HOOKS];
    int   n_gcov_dump;
    void *seen_gcov_reset[MAX_NATIVE_HOOKS];
    int   n_gcov_reset;
    void *seen_llvm_write[MAX_NATIVE_HOOKS];
    int   n_llvm_write;
    void *seen_llvm_reset[MAX_NATIVE_HOOKS];
    int   n_llvm_reset;
    const char *llvm_filename;
    int   do_dump;
    int   do_reset;
    int   gcov_hits;
    int   llvm_hits;
} native_walk_ctx;

static int already_seen(void **arr, int *count, void *ptr) {
    if (!ptr) return 1;
    for (int i = 0; i < *count; i++) {
        if (arr[i] == ptr) return 1;
    }
    if (*count < MAX_NATIVE_HOOKS) {
        arr[(*count)++] = ptr;
    }
    return 0;
}

static void probe_handle(void *handle, native_walk_ctx *ctx) {
    if (!handle) return;

    if (ctx->do_dump) {
        void *gcov_dump = dlsym(handle, "__gcov_dump");
        if (!already_seen(ctx->seen_gcov_dump, &ctx->n_gcov_dump, gcov_dump)) {
            ((void_fn)gcov_dump)();
            ctx->gcov_hits++;
        }

        void *llvm_write = dlsym(handle, "__llvm_profile_write_file");
        if (!already_seen(ctx->seen_llvm_write, &ctx->n_llvm_write, llvm_write)) {
            if (ctx->llvm_filename && ctx->llvm_filename[0] != '\0') {
                void *set_fn = dlsym(handle, "__llvm_profile_set_filename");
                if (set_fn) {
                    ((set_filename_fn)set_fn)(ctx->llvm_filename);
                }
            }
            ((int_fn)llvm_write)();
            ctx->llvm_hits++;
        }
    }

    if (ctx->do_reset) {
        void *gcov_reset = dlsym(handle, "__gcov_reset");
        if (!already_seen(ctx->seen_gcov_reset, &ctx->n_gcov_reset, gcov_reset)) {
            ((void_fn)gcov_reset)();
            ctx->gcov_hits++;
        }

        void *llvm_reset = dlsym(handle, "__llvm_profile_reset_counters");
        if (!already_seen(ctx->seen_llvm_reset, &ctx->n_llvm_reset, llvm_reset)) {
            ((void_fn)llvm_reset)();
            ctx->llvm_hits++;
        }
    }
}

static int phdr_callback(struct dl_phdr_info *info, size_t size, void *data) {
    (void)size;
    native_walk_ctx *ctx = (native_walk_ctx *)data;
    const char *name = info->dlpi_name;
    if (!name || name[0] == '\0') {
        // Main executable
        void *h = dlopen(NULL, RTLD_LAZY | RTLD_NOLOAD);
        if (h) {
            probe_handle(h, ctx);
            dlclose(h);
        }
        return 0;
    }
    // Skip vDSO pseudo-library
    if (strstr(name, "linux-vdso") != NULL) {
        return 0;
    }
    void *h = dlopen(name, RTLD_LAZY | RTLD_NOLOAD);
    if (h) {
        probe_handle(h, ctx);
        dlclose(h);
    }
    return 0;
}

static void run_native_walk(native_walk_ctx *ctx) {
    // 1. Check RTLD_DEFAULT (main executable + globally visible libs)
    probe_handle(RTLD_DEFAULT, ctx);
    // 2. Iterate every loaded shared object (.so) so multi-.so projects (e.g. C++/Rust libs)
    //    with statically-linked profile runtimes all get flushed/reset.
    dl_iterate_phdr(phdr_callback, ctx);
}
*/
import "C"

import "unsafe"

func nativeDumpAll(llvmPattern string) nativeDumpResult {
	var ctx C.native_walk_ctx
	ctx.do_dump = 1
	var cPat *C.char
	if llvmPattern != "" {
		cPat = C.CString(llvmPattern)
		defer C.free(unsafe.Pointer(cPat))
		ctx.llvm_filename = cPat
	}

	C.run_native_walk(&ctx)

	var backends []string
	if ctx.gcov_hits > 0 {
		backends = append(backends, "gcov")
	}
	if ctx.llvm_hits > 0 {
		backends = append(backends, "llvm")
	}
	total := int(ctx.gcov_hits + ctx.llvm_hits)
	return nativeDumpResult{
		available:   true,
		backends:    backends,
		dumpedCount: total,
	}
}

func nativeResetAll() nativeResetResult {
	var ctx C.native_walk_ctx
	ctx.do_reset = 1
	C.run_native_walk(&ctx)

	var backends []string
	if ctx.gcov_hits > 0 {
		backends = append(backends, "gcov")
	}
	if ctx.llvm_hits > 0 {
		backends = append(backends, "llvm")
	}
	return nativeResetResult{
		backends:   backends,
		resetCount: int(ctx.gcov_hits + ctx.llvm_hits),
	}
}
