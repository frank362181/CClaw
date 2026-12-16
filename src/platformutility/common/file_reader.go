/**
* 带缓存的文件读取类
**/

package common

import (
	"container/list"
	"errors"
	"io"
	"os"
	"sync"
)

const (
	defaultChunkCacheMaxBytes   = 1024 * 1024 * 64 //分片缓存总容量上限
	defaultChunkCacheMaxEntries = 2048             // 分片缓存条数上限
)

// ChunkKey 每个chunk对应的key
type ChunkKey struct {
	path        string
	offset      int64
	limit       int
	size        int64
	modTimeNano int64
}

// 每个块的内容
type fileChunkEntry struct {
	key     ChunkKey
	content []byte
	next    int64
}

// ChunkCache 文件数据块缓存
type ChunkCache struct {
	lock sync.Mutex

	order    *list.List //FIFO策略,front = 最近使用的
	items    map[ChunkKey]*list.Element
	curBytes int
	maxBytes int
	maxItems int
}

var cc = GetSingleton(func() *ChunkCache {
	return &ChunkCache{
		order:    list.New(),
		items:    make(map[ChunkKey]*list.Element, 256),
		maxBytes: defaultChunkCacheMaxBytes,
		maxItems: defaultChunkCacheMaxEntries,
	}
}).Instance()

func GetChunkCache() *ChunkCache {
	return cc
}

func (c *ChunkCache) Get(key ChunkKey) ([]byte, int64, bool) {
	c.lock.Lock()
	defer c.lock.Unlock()

	element, ok := c.items[key]
	if !ok {
		return nil, 0, false
	}

	c.order.MoveToFront(element)
	entry := element.Value.(*fileChunkEntry)
	return entry.content, entry.next, true
}

func (c *ChunkCache) Put(key ChunkKey, content []byte, next int64) {
	if len(content) == 0 {
		return
	}

	c.lock.Lock()
	defer c.lock.Unlock()

	if element, ok := c.items[key]; ok {
		c.order.MoveToFront(element)
		return
	}

	// copy content
	cached := make([]byte, len(content))
	copy(cached, content)

	entry := &fileChunkEntry{key: key, content: cached, next: next}
	c.items[key] = c.order.PushFront(entry)
	c.curBytes += len(cached)

	for c.order.Len() > c.maxItems || (c.curBytes > c.maxBytes && c.order.Len() > 1) {
		old := c.order.Back()
		if old == nil {
			break
		}

		c.order.Remove(old)
		oldEntry := old.Value.(*fileChunkEntry)
		delete(c.items, oldEntry.key)
		c.curBytes -= len(oldEntry.content)
	}
}

func GenerateChunkKey(path string, offset int64, limit int, size, modTimeNano int64) ChunkKey {
	return ChunkKey{
		path:        path,
		offset:      offset,
		limit:       limit,
		size:        size,
		modTimeNano: modTimeNano,
	}
}

// ReadFileChunk 从 offset 起读取一个分片。
// 返回值 next 是下一分片的起点(字节); 若分片尾部截断了多字节 UTF-8 字符,
// 会回退到字符边界并让 next 与 content 长度一致, 保证各分片按 next 拼接无缺口、无乱码
func ReadFileChunk(file *os.File, size, offset int64, limit int) ([]byte, int64, error) {
	buf := make([]byte, limit)
	n, err := file.ReadAt(buf, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, 0, err
	}

	content := buf[:n]
	next := offset + int64(n)
	if next < size {
		content = TrimIncompleteUTF8Tail(content)
		next = offset + int64(len(content))
	}

	if next <= offset {
		// 极端兜底(异常文件/limit过小):保证cursor向前推进,避免客户端死循环
		next = offset + int64(n)
	}

	return content, next, nil
}
