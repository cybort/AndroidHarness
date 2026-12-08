package sandbox

import (
 "context"
 "crypto/sha256"
 "encoding/hex"
 "fmt"
 "os"
 "strings"
 "testing"
 "time"
)
func wasm(s string) []byte { b,e:=hex.DecodeString(s);if e!=nil{panic(e)};return b }
const prefix="0061736d0100000001040160000003020100"
const export="070a01065f73746172740000"
func request(b []byte) Request{return Request{SHA256:fmt.Sprintf("%x",sha256.Sum256(b)),MemoryMB:64,TimeoutSeconds:2}}
func TestSuccessAndIntegrity(t *testing.T){
 b:=wasm(prefix+export+"0a040102000b");q:=request(b)
 if r:=Run(context.Background(),b,q);!r.OK{t.Fatal(r)}
 q.SHA256=strings.Repeat("0",64)
 if r:=Run(context.Background(),b,q);r.OK||!strings.Contains(r.Error,"integrity"){t.Fatal(r)}
}
func TestMemoryLimit(t *testing.T){
 b:=wasm(prefix+"050401008001"+export+"0a040102000b");q:=request(b);q.MemoryMB=1
 if r:=Run(context.Background(),b,q);r.OK{t.Fatal("over-limit memory accepted")}
}
func TestCancellation(t *testing.T){
 b:=wasm(prefix+export+"0a0901070003400c000b0b");q:=request(b);q.TimeoutSeconds=10
 ctx,cancel:=context.WithCancel(context.Background());defer cancel()
 start:=time.Now();timer:=time.AfterFunc(100*time.Millisecond,cancel);defer timer.Stop()
 r:=Run(ctx,b,q)
 if r.OK||!strings.Contains(r.Error,"canceled")||time.Since(start)>3*time.Second{t.Fatal(r)}
}
func TestTimeout(t *testing.T){
 b:=wasm(prefix+export+"0a0901070003400c000b0b");q:=request(b);q.TimeoutSeconds=1
 start:=time.Now();r:=Run(context.Background(),b,q)
 if r.OK||!strings.Contains(r.Error,"deadline")||time.Since(start)>4*time.Second{t.Fatal(r)}
}
func TestInputLimits(t *testing.T){
 b:=wasm(prefix+export+"0a040102000b");q:=request(b);q.Stdin=strings.Repeat("x",MaxInput+1)
 if r:=Run(context.Background(),b,q);r.OK{t.Fatal("oversized input accepted")}
}
func TestOutputLimit(t *testing.T){
 w:=&capped{};p:=make([]byte,MaxOutput+1)
 if n,e:=w.Write(p);e!=nil||n!=len(p)||w.Len()!=MaxOutput||!w.truncated{t.Fatal(n,e)}
}
func TestWasiGuest(t *testing.T){
 p:=os.Getenv("KEEL_WASI_FIXTURE");if p==""{t.Skip("CI compiles the WASI guest")}
 b,e:=os.ReadFile(p);if e!=nil{t.Fatal(e)}
 t.Setenv("KEEL_HOST_PROBE","private host environment")
 q:=request(b);q.Stdin="hello";q.Args=[]string{"world"};q.TimeoutSeconds=15
 r:=Run(context.Background(),b,q)
 if !r.OK||!strings.Contains(r.Stdout,"OK:hello:world")||strings.Contains(r.Stdout,"private host environment"){t.Fatal(r)}
}
