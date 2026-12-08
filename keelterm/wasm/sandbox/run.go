// Package sandbox implements capability-free WASI command execution. It does
// not implement a native shell, a Linux compatibility layer or an OS sandbox.
package sandbox

import (
 "bytes"
 "context"
 "crypto/sha256"
 "encoding/hex"
 "errors"
 "fmt"
 "strings"
 "time"

 "github.com/tetratelabs/wazero"
 "github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
 "github.com/tetratelabs/wazero/sys"
)

const MaxModule = 8 << 20
const MaxInput = 64 << 10
const MaxOutput = 128 << 10
var slots = make(chan struct{}, 2)

type Request struct {
 SHA256 string `json:"sha256"`
 Args []string `json:"args"`
 Stdin string `json:"stdin"`
 MemoryMB int `json:"memoryMB"`
 TimeoutSeconds int `json:"timeoutSeconds"`
}
type Result struct {
 OK bool `json:"ok"`
 Stdout string `json:"stdout"`
 Stderr string `json:"stderr"`
 Error string `json:"error,omitempty"`
 ExitCode *uint32 `json:"exitCode,omitempty"`
 Truncated bool `json:"truncated"`
}
func failure(err error) Result { return Result{Error: err.Error()} }
type capped struct { buf bytes.Buffer; truncated bool }
func (w *capped) Len() int { return w.buf.Len() }
func (w *capped) String() string { return w.buf.String() }
func (w *capped) Write(p []byte) (int,error) {
 n:=len(p); remain:=MaxOutput-w.Len()
 if remain<n { w.truncated=true; p=p[:remain] }
 _,err:=w.buf.Write(p)
 return n,err
}

func Run(parent context.Context, module []byte, q Request) (res Result) {
 if len(module)<8 || len(module)>MaxModule || !bytes.Equal(module[:8],[]byte{0,97,115,109,1,0,0,0}) {
  return failure(errors.New("invalid or oversized core WebAssembly module"))
 }
 expected,err:=hex.DecodeString(q.SHA256)
 digest:=sha256.Sum256(module)
 if err!=nil || !bytes.Equal(expected,digest[:]) { return failure(errors.New("module integrity check failed")) }
 if q.MemoryMB<1 || q.MemoryMB>64 || q.TimeoutSeconds<1 || q.TimeoutSeconds>30 {
  return failure(errors.New("memory must be 1..64 MiB and timeout 1..30 seconds"))
 }
 size:=len(q.Stdin)
 if len(q.Args)>128 { return failure(errors.New("too many arguments")) }
 for _,a:=range q.Args {
  if strings.ContainsRune(a,0) || len(a)>MaxInput { return failure(errors.New("invalid argument")) }
  size+=len(a)+1
 }
 if size>MaxInput { return failure(errors.New("input exceeds 64 KiB")) }
 ctx,cancel:=context.WithTimeout(parent,time.Duration(q.TimeoutSeconds)*time.Second)
 defer cancel()
 select {
 case <-ctx.Done(): return failure(ctx.Err())
 case slots<-struct{}{}: defer func(){<-slots}()
 default: return failure(errors.New("sandbox busy"))
 }
 if err:=ctx.Err();err!=nil{return failure(err)}
 out,stderr:=&capped{},&capped{}
 defer func(){
  res.Stdout=out.String();res.Stderr=stderr.String();res.Truncated=out.truncated||stderr.truncated
  if e:=ctx.Err();e!=nil{res.OK=false;res.Error=e.Error()}
 }()
 // No compilation cache shared with other jobs, no filesystem preopens,
 // sockets, host environment, native imports, or secret resolver.
 rt:=wazero.NewRuntimeWithConfig(ctx,wazero.NewRuntimeConfigInterpreter().
  WithMemoryLimitPages(uint32(q.MemoryMB)*16).WithCloseOnContextDone(true).WithDebugInfoEnabled(false))
 defer rt.Close(context.Background())
 if _,err=wasi_snapshot_preview1.Instantiate(ctx,rt);err!=nil{return failure(err)}
 compiled,err:=rt.CompileModule(ctx,module)
 if err!=nil{return failure(err)}
 def,ok:=compiled.ExportedFunctions()["_start"]
 if !ok||len(def.ParamTypes())!=0||len(def.ResultTypes())!=0{return failure(errors.New("WASI command requires _start() -> ()"))}
 cfg:=wazero.NewModuleConfig().WithName("guest").WithStartFunctions().
  WithArgs(append([]string{"guest"},q.Args...)...).
  WithStdin(strings.NewReader(q.Stdin)).WithStdout(out).WithStderr(stderr)
 mod,err:=rt.InstantiateModule(ctx,compiled,cfg)
 if err==nil{_,err=mod.ExportedFunction("_start").Call(ctx)}
 code:=uint32(0)
 if err!=nil{
  var exit *sys.ExitError
  if !errors.As(err,&exit){return failure(err)}
  code=exit.ExitCode()
  if code!=0{return Result{Error:fmt.Sprintf("guest exited with code %d",code),ExitCode:&code}}
 }
 return Result{OK:true,ExitCode:&code}
}
