package common

import (
	"sort"
	"strings"
)

// Unique 确保数组中每个元素仅出现一次,并以原来数组的数据类型
func Unique[T comparable](s []T) []T {
	seen := make(map[T]struct{}, len(s))
	result := make([]T, 0, len(s))
	for _, v := range s {
		if _, ok := seen[v]; !ok {
			seen[v] = struct{}{}
			result = append(result, v)
		}
	}

	return result
}

// AllSame 用来判断数组中所有元素都相同
// 这里要注意的是：T的成员必须支持 ==/!=的判断操作
func AllSame[T comparable](a []T) bool {
	for i := 1; i < len(a); i++ {
		if a[i] != a[0] {
			return false
		}
	}

	return true
}

// IsAlternative 用来判断调用签名序列是否为二元交替(A,B,A,B...)
func IsAlternative[T comparable](a []T) bool {
	if len(a) < 2 || a[0] == a[1] {
		return false
	}

	for i := 2; i < len(a); i++ {
		if a[i] != a[i-2] {
			return false
		}
	}

	return true
}

// RemoveInB 从a中删除出现在b中元素
func RemoveInB[T comparable](a, b []T) []T {
	set := make(map[T]struct{}, len(b))

	for _, v := range b {
		set[v] = struct{}{}
	}

	result := make([]T, 0, len(a))
	for _, v := range a {
		if _, ok := set[v]; !ok {
			result = append(result, v)
		}
	}

	return result
}

func Contains[T comparable](a []T, b T) bool {
	set := make(map[T]struct{}, len(a))
	for _, v := range a {
		set[v] = struct{}{}
	}

	_, ok := set[b]
	return ok
}

func SortSlice[V any](m map[string]V) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		if strings.Contains(name, "\x00") {
			continue
		}

		names = append(names, name)
	}

	sort.Strings(names)
	return names
}
