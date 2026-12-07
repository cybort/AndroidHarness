//go:build android && cgo

package main
/*
#include <stdlib.h>
*/
import "C"
import(
 "context"
 "encoding/json"
 "sync"
 "unsafe"
 "github.com/cybort/AndroidHarness/keelterm/wasm/sandbox"
)
type job struct{ctx context.Context;cancel context.CancelFunc;started bool}
var jobs=struct{sync.Mutex;next int64;m map[int64]*job}{m:map[int64]*job{}}
func answer(r sandbox.Result)*C.char{b,_:=json.Marshal(r);return C.CString(string(b))}
//export WasmNewJob
func WasmNewJob() C.longlong{
 jobs.Lock();defer jobs.Unlock()
 if len(jobs.m)>=4{return 0}
 jobs.next++;ctx,cancel:=context.WithCancel(context.Background());jobs.m[jobs.next]=&job{ctx:ctx,cancel:cancel}
 return C.longlong(jobs.next)
}
//export WasmCancel
func WasmCancel(id C.longlong){jobs.Lock();defer jobs.Unlock();if j:=jobs.m[int64(id)];j!=nil{j.cancel()}}
//export WasmRelease
func WasmRelease(id C.longlong){jobs.Lock();defer jobs.Unlock();if j:=jobs.m[int64(id)];j!=nil{j.cancel();delete(jobs.m,int64(id))}}
//export WasmRun
func WasmRun(id C.longlong,module unsafe.Pointer,n C.int,request unsafe.Pointer,k C.int)*C.char{
 if module==nil||request==nil||n<8||n>sandbox.MaxModule||k<2||k>262144{return answer(sandbox.Result{Error:"invalid request size"})}
 jobs.Lock();j:=jobs.m[int64(id)]
 if j==nil||j.started{jobs.Unlock();return answer(sandbox.Result{Error:"unknown or used job"})}
 j.started=true;jobs.Unlock()
 var q sandbox.Request
 if e:=json.Unmarshal(C.GoBytes(request,k),&q);e!=nil{return answer(sandbox.Result{Error:"invalid request JSON"})}
 return answer(sandbox.Run(j.ctx,C.GoBytes(module,n),q))
}
//export WasmFree
func WasmFree(p unsafe.Pointer){C.free(p)}
func main(){}
