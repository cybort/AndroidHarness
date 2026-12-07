package main
import("fmt";"io";"os")
func main(){
 if os.Getenv("KEEL_HOST_PROBE")!=""{panic("environment leaked")}
 if f,e:=os.Open("/etc/passwd");e==nil{f.Close();panic("host read available")}
 if f,e:=os.Create("/keel-host-probe");e==nil{f.Close();panic("host write available")}
 b,e:=io.ReadAll(os.Stdin);if e!=nil{panic(e)}
 fmt.Printf("OK:%s:%s",b,os.Args[1])
}
