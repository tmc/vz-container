// buf reads buf.yaml and buf.gen.yaml from the repository root, so run it from
// there (this directive executes in the proto/ directory).
//
//go:generate bash -c "cd .. && go run github.com/bufbuild/buf/cmd/buf@latest generate --path proto/sandbox.proto"

package proto
