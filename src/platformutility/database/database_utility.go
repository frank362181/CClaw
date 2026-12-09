/**
* 通用的数据库操作所需的工具函数
**/

package database

import (
	"strings"

	"gorm.io/gorm"
	pCommon "my.favorite/platformutility/common"
)

// ValidFieldName 判断字段名是否合法; true/false:合法/非法
func ValidFieldName(fieldName string) bool {
	fieldName = strings.ToLower(fieldName)
	if fieldName == pCommon.BlankString {
		return false
	}

	for _, r := range fieldName {
		isLower := r >= 'a' && r <= 'z'
		isUpper := r >= 'A' && r <= 'Z'
		idDigit := r >= '0' && r <= '9'
		if !isLower && !isUpper && !idDigit && r != '_' {
			return false
		}
	}

	return true
}

func BuildWhereQuery(query *gorm.DB, fieldName string, fieldValue any) *gorm.DB {
	fieldName = strings.TrimSpace(fieldName)
	if fieldName == pCommon.BlankString || query == nil {
		return query
	}

	if fieldValue == nil {
		return query
	}

	if text, ok := fieldValue.(string); ok && strings.TrimSpace(text) == pCommon.BlankString {
		// 空值 = 不限制租户
		return query
	}

	if !ValidFieldName(fieldName) {
		return query
	}

	return query.Where(fieldName+" = ?", fieldValue)
}
