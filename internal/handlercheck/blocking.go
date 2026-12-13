package handlercheck

import (
	"go/types"
	"strings"
)

const httpPath = "net/http"

// blocking reports whether a call of fn waits on Discord, outbound HTTP, another process, a
// wait group or condition, or a sleep (the package doc lists them).
func (c *checker) blocking(fn *types.Func) bool {
	if c.blockingFn[fn.FullName()] || isRESTMethod(fn.Signature()) {
		return true
	}
	if recv := fn.Signature().Recv(); recv != nil {
		return blockingMethod(recv.Type(), fn)
	}
	if fn.Pkg() == nil {
		return false
	}
	switch fn.Pkg().Path() {
	case "time":
		return fn.Name() == "Sleep"
	case "net":
		return strings.HasPrefix(fn.Name(), "Dial")
	case httpPath:
		switch fn.Name() {
		case "Get", "Head", "Post", "PostForm":
			return true
		}
	}
	return false
}

// isRESTMethod reports whether sig's last parameter is ...rest.RequestOpt.
func isRESTMethod(sig *types.Signature) bool {
	if !sig.Variadic() {
		return false
	}
	s, ok := sig.Params().At(sig.Params().Len() - 1).Type().(*types.Slice)
	return ok && isNamed(s.Elem(), "github.com/disgoorg/disgo/rest", "RequestOpt")
}

// blockingMethod reports whether fn, a method of recv, blocks.
func blockingMethod(recv types.Type, fn *types.Func) bool {
	if p, ok := recv.(*types.Pointer); ok {
		recv = p.Elem()
	}
	name := fn.Name()
	switch {
	case isNamed(recv, httpPath, "Client"):
		return true
	case isNamed(recv, httpPath, "Transport"):
		return name == "RoundTrip"
	case isNamed(recv, "net", "Dialer"):
		return strings.HasPrefix(name, "Dial")
	case isNamed(recv, "os/exec", "Cmd"):
		return name == "Run" || name == "Output" || name == "CombinedOutput" || name == "Wait"
	case isNamed(recv, "sync", "WaitGroup"), isNamed(recv, "sync", "Cond"):
		return name == "Wait"
	}
	return types.IsInterface(recv) && isHTTPDo(fn.Signature())
}

// isHTTPDo reports whether sig is func(*http.Request) (*http.Response, error): http.Client's
// Do, and http.RoundTripper's RoundTrip too.
func isHTTPDo(sig *types.Signature) bool {
	if sig.Params().Len() != 1 || sig.Results().Len() != 2 {
		return false
	}
	req, ok := sig.Params().At(0).Type().(*types.Pointer)
	if !ok || !isNamed(req.Elem(), httpPath, "Request") {
		return false
	}
	resp, ok := sig.Results().At(0).Type().(*types.Pointer)
	return ok && isNamed(resp.Elem(), httpPath, "Response") &&
		types.Identical(sig.Results().At(1).Type(), types.Universe.Lookup("error").Type())
}

// isNamed reports whether t is the named type path.name.
func isNamed(t types.Type, path, name string) bool {
	n, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return false
	}
	obj := n.Obj()
	return obj.Name() == name && obj.Pkg() != nil && obj.Pkg().Path() == path
}
