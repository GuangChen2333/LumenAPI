package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lumenapi/lumenapi/internal/auth"
	"github.com/lumenapi/lumenapi/internal/store"
)

type credentials struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (a *API) session(c *gin.Context, u *store.User) {
	token, err := a.signer.Issue(u.ID)
	if err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"token": token, "user": u})
}

func (a *API) login(c *gin.Context) {
	var in credentials
	if c.ShouldBindJSON(&in) != nil {
		fail(c, http.StatusBadRequest, "请求格式错误")
		return
	}
	u, err := a.st.UserByEmail(c.Request.Context(), strings.ToLower(strings.TrimSpace(in.Email)))
	if err != nil || !auth.CheckPassword(u.PasswordHash, in.Password) {
		fail(c, http.StatusUnauthorized, "邮箱或密码错误")
		return
	}
	a.session(c, u)
}

func (a *API) me(c *gin.Context) { c.JSON(http.StatusOK, currentUser(c)) }
