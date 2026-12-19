package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service/authz"

	"github.com/gin-gonic/gin"
)

// GetUserRoles lists the built-in administrator tiers and their baseline
// permission matrices for the tier selector. It does not include per-user
// overrides.
func GetUserRoles(c *gin.Context) {
	type tierOption struct {
		Role       int    `json:"role"`
		Level      string `json:"level"`
		Key        string `json:"key"`
		Name       string `json:"name"`
		Rank       int    `json:"rank"`
		BuiltIn    bool   `json:"builtin"`
		Assignable bool   `json:"assignable"`
	}
	roles := authz.Roles()
	options := make([]tierOption, 0, len(roles)+1)
	grants := make(map[string]authz.PermissionsMap, len(roles))
	for _, role := range roles {
		if role.Key == authz.BuiltInRoleAdmin {
			continue
		}
		options = append(options, tierOption{Role: role.Role, Level: role.Level, Key: role.Key, Name: role.Name, Rank: role.Rank, BuiltIn: role.BuiltIn, Assignable: role.Assignable})
		if role.Enabled {
			grants[role.Key] = role.Grants
		}
	}
	options = append(options, tierOption{Role: common.RoleCommonUser, Level: "", Key: "", Name: "Common User", Rank: 5, BuiltIn: true, Assignable: true})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"roles":             options,
			"resources":         authz.Catalog(),
			"grants":            grants,
			"sensitive_actions": authz.SensitiveActions(),
		},
	})
}

// GetPermissionCatalog returns the permission schema used by the client to
// render the permission editor: the registry of resources with their actions
// and display label keys, plus the roles with their baseline grant matrices.
// Defining it in the authz package keeps the schema in a single place.
func GetPermissionCatalog(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"resources":         authz.Catalog(),
			"roles":             authz.Roles(),
			"sensitive_actions": authz.SensitiveActions(),
		},
	})
}
