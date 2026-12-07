//go:build wazero

package main

import (
	"bytes"
	"context"
	"errors"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"
	"io"
	"testing/fstest"
)

func wasmAvailable() bool { return true }

// Fresh runtime per invocation; interpreter avoids JIT/executable memory
// requirements in Android's c-shared embedding. No host files, env, sockets,
// shell functions, secret resolver, or experimental listeners are installed.
func runWASM(ctx context.Context, b []byte, pages uint32, argv []string, stdin []byte, stdout, stderr io.Writer) error {
	cfg := wazero.NewRuntimeConfigInterpreter().WithMemoryLimitPages(pages).WithCloseOnContextDone(true).WithDebugInfoEnabled(false)
	r := wazero.NewRuntimeWithConfig(ctx, cfg)
	defer r.Close(context.Background())
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, r); err != nil {
		return err
	}
	compiled, err := r.CompileModule(ctx, b)
	if err != nil {
		return err
	}
	def, ok := compiled.ExportedFunctions()["_start"]
	if !ok || len(def.ParamTypes()) != 0 || len(def.ResultTypes()) != 0 {
		return errors.New("WASI command requires _start() -> ()")
	}
	mc := wazero.NewModuleConfig().WithName("guest").WithArgs(argv...).WithStdin(bytes.NewReader(stdin)).WithStdout(stdout).WithStderr(stderr).WithStartFunctions()
	if snap := snapshotFromContext(ctx); len(snap) > 0 {
		files := fstest.MapFS{}
		for name, data := range snap {
			files[name] = &fstest.MapFile{Data: data, Mode: 0400}
		}
		mc = mc.WithFS(files)
	}
	mod, err := r.InstantiateModule(ctx, compiled, mc)
	if err != nil {
		return err
	}
	_, err = mod.ExportedFunction("_start").Call(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var exit *sys.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 0 {
		return nil
	}
	return err
}
