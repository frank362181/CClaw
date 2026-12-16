/**
* 获取业务扩展对象的入口类以及入口函数
**/

package common

// GetPlanDisplayPolicy 取展示策略
func GetPlanDisplayPolicy(policy IPlanDisplayPolicy) IPlanDisplayPolicy {
	if policy == nil {
		return NopPlanDisplayPolicy{}
	}

	return policy
}

// GetContentPolicy 取策略,nil 返回Nop
func GetContentPolicy(policy ISopContentPolicy) ISopContentPolicy {
	if policy == nil {
		return NopSopContentPolicy{}
	}

	return policy
}

func GetResultPolicy(policy ISopResultPolicy) ISopResultPolicy {
	if policy == nil {
		return NopResultPolicy{}
	}

	return policy
}
