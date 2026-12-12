package common

const (
	TruncatedMarker = "…"
)

const (
	ArtifactKindText = "text"
	ArtifactKindFile = "file"
	ArtifactKindDir  = "dir"
	ArtifactKindJson = "json"

	ArtifactContentField = "__content__"
)

// Artifact 产物引用(name -> 可解析的定位)
type Artifact struct {
	Name         string            // 产物名
	ArtifactKind string            // file | dir | json | text
	AbsolutePath string            // 绝对路径
	Context      string            // 文本正文(text有效,如 merge产物)
	Digest       string            // 内容指纹
	Fields       map[string]string // 常用字段预取(path|file|pages|files_need_ocr...)
}
