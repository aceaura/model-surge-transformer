// Package imports 守内核纯净：ir/codec/shape/wireparam/bridge 与根门面
// 不得 import 服务壳（store/adminapi/config/cmd），见设计文档 §12.3。
package imports

import (
	"go/parser"
	"io/fs"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

const module = "github.com/aceaura/model-surge-transformer/backend"

var kernelPrefixes = []string{
	module + "/ir",
	module + "/codec",
	module + "/wireparam",
	module + "/bridge",
	module + "/internal/textsafe",
}

var forbidden = []string{
	module + "/store",
	module + "/adminapi",
	module + "/config",
	module + "/cmd",
	module + "/apperr",
}

func TestKernelDoesNotImportShell(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, root, nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse root: %v", err)
	}
	_ = pkgs
	// 逐内核目录递归检查。
	for _, prefix := range kernelPrefixes {
		dir := filepath.Join(root, strings.TrimPrefix(prefix, module+"/"))
		err := filepath.Walk(dir, func(path string, info fs.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() || !strings.HasSuffix(path, ".go") {
				return nil
			}
			f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, imp := range f.Imports {
				p := strings.Trim(imp.Path.Value, `"`)
				for _, bad := range forbidden {
					if p == bad || strings.HasPrefix(p, bad+"/") {
						t.Errorf("%s imports forbidden shell package %s", path, p)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
	// 根门面文件同样受约束。
	f, err := parser.ParseFile(fset, filepath.Join(root, "transformer.go"), nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse facade: %v", err)
	}
	for _, imp := range f.Imports {
		p := strings.Trim(imp.Path.Value, `"`)
		for _, bad := range forbidden {
			if p == bad || strings.HasPrefix(p, bad+"/") {
				t.Errorf("transformer.go imports forbidden shell package %s", p)
			}
		}
	}
}