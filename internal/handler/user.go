package handler

import (
	"log"
	"net/http"
	"strconv"
	"strings"

	"doc-share/internal/database"
	"doc-share/internal/middleware"
	"doc-share/internal/model"
	"doc-share/internal/util"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// UsersPage 用户管理页（仅 admin）
func (a *App) UsersPage(c *gin.Context) {
	pg := parseWebPage(c)
	tx := a.DB.Model(&model.User{})
	var total int64
	tx.Count(&total)
	pg = pg.withTotal(total)
	var users []model.User
	tx.Order("id asc").Offset(pg.Offset).Limit(pg.Size).Find(&users)
	data := gin.H{
		"title":       "用户管理",
		"users":       users,
		"totpOn":      a.Settings().TOTPEnabled,
		"oauthByUser": loadUserOAuthProviders(a.DB, users),
	}
	for k, v := range pagerFields(pg, "/console/users", "") {
		data[k] = v
	}
	a.render(c, "users.html", data)
}

// loadUserOAuthProviders 批量查出本页用户绑定的三方登录方式，无绑定则 map 中无该 key。
func loadUserOAuthProviders(db *gorm.DB, users []model.User) map[uint][]string {
	out := map[uint][]string{}
	if db == nil || len(users) == 0 {
		return out
	}
	ids := make([]uint, len(users))
	for i := range users {
		ids[i] = users[i].ID
	}
	var idents []model.OAuthIdentity
	if err := db.Select("user_id", "provider").Where("user_id IN ?", ids).Find(&idents).Error; err != nil {
		log.Printf("[users] 查询 OAuth 绑定失败: %v", err)
		return out
	}
	seen := map[uint]map[string]bool{}
	for _, id := range idents {
		p := strings.ToLower(strings.TrimSpace(id.Provider))
		if !model.IsOAuthProvider(p) {
			continue
		}
		if seen[id.UserID] == nil {
			seen[id.UserID] = map[string]bool{}
		}
		if seen[id.UserID][p] {
			continue
		}
		seen[id.UserID][p] = true
		out[id.UserID] = append(out[id.UserID], p)
	}
	// 展示顺序固定：按 model.OAuthProviders（GitHub → Google → Gitee → GitLab → QQ）
	for uid, ps := range out {
		ordered := make([]string, 0, len(ps))
		for _, want := range model.OAuthProviders {
			for _, p := range ps {
				if p == want {
					ordered = append(ordered, p)
					break
				}
			}
		}
		out[uid] = ordered
	}
	return out
}

type userReq struct {
	Username string  `form:"username" json:"username"`
	Nickname string  `form:"nickname" json:"nickname"`
	Avatar   *string `form:"avatar" json:"avatar"` // 指针：区分“未传”与“传空清空”
	Role     string  `form:"role" json:"role"`
	Status   *int    `form:"status" json:"status"` // 指针：区分“未传”与“传 0”，避免只改密码时误禁用
	Password string  `form:"password" json:"password"`
	Email    string  `json:"email"` // 编辑弹窗总是提交，空即清空
	Phone    string  `json:"phone"`
}

// validAvatar 头像 URL 长度校验
func validAvatar(avatar string) bool {
	return len([]rune(strings.TrimSpace(avatar))) <= 500
}

// CreateUser 新建用户
func (a *App) CreateUser(c *gin.Context) {
	var req userReq
	if err := c.ShouldBind(&req); err != nil || req.Username == "" || req.Password == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "用户名和密码不能为空"})
		return
	}
	if len(req.Password) < 6 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "密码至少 6 位"})
		return
	}
	if req.Role != model.RoleAdmin && req.Role != model.RoleViewer {
		req.Role = model.RoleViewer
	}
	var exists int64
	a.DB.Model(&model.User{}).Where(database.EqCI(a.DB, "username"), req.Username).Count(&exists)
	if exists > 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "用户名已存在"})
		return
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	user := model.User{
		Username:     req.Username,
		Nickname:     req.Nickname,
		Role:         req.Role,
		Status:       model.StatusEnabled,
		PasswordHash: string(hash),
	}
	if req.Avatar != nil {
		if !validAvatar(*req.Avatar) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "头像地址过长"})
			return
		}
		user.Avatar = strings.TrimSpace(*req.Avatar)
	}
	if req.Status != nil && *req.Status == model.StatusDisabled {
		user.Status = model.StatusDisabled
	}
	if err := a.DB.Create(&user).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "创建失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": user})
}

// UpdateUser 修改用户资料 / 角色 / 状态 / 重置密码
func (a *App) UpdateUser(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	var user model.User
	if err := a.DB.First(&user, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "用户不存在"})
		return
	}
	var req userReq
	_ = c.ShouldBind(&req)

	if req.Nickname != "" {
		user.Nickname = req.Nickname
	}
	if req.Avatar != nil {
		if !validAvatar(*req.Avatar) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "头像地址过长"})
			return
		}
		user.Avatar = strings.TrimSpace(*req.Avatar)
	}
	if req.Role == model.RoleAdmin || req.Role == model.RoleViewer {
		user.Role = req.Role
	}
	// 邮箱/手机：编辑弹窗总是提交，空即清空；格式+唯一性校验（排除自己）
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email != "" && !util.ValidEmail(email) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "邮箱格式不正确"})
		return
	}
	if email != "" {
		var n int64
		a.DB.Model(&model.User{}).Where("LOWER(email) = ? AND id <> ?", email, user.ID).Count(&n)
		if n > 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "该邮箱已被其他账号使用"})
			return
		}
	}
	emailVerified := user.EmailVerified
	if email != strings.ToLower(strings.TrimSpace(user.Email)) {
		// 管理端改邮箱无验证码，清零验证标记，避免 OAuth 按邮箱误合并
		emailVerified = false
	}
	if email == "" {
		emailVerified = false
	}
	user.Email = email
	user.EmailVerified = emailVerified
	phone := strings.TrimSpace(req.Phone)
	if phone != "" && !util.ValidPhone(phone) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "手机号格式不正确"})
		return
	}
	if phone != "" {
		var n int64
		a.DB.Model(&model.User{}).Where("phone = ? AND id <> ?", phone, user.ID).Count(&n)
		if n > 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "该手机号已被其他账号使用"})
			return
		}
	}
	user.Phone = phone
	if req.Status != nil && (*req.Status == model.StatusEnabled || *req.Status == model.StatusDisabled) {
		user.Status = *req.Status
	}
	// 只更新资料字段，避免 Save 整行把并发写入的锁定/动态口令状态盖掉
	updates := map[string]any{
		"nickname":       user.Nickname,
		"email":          user.Email,
		"email_verified": user.EmailVerified,
		"phone":          user.Phone,
		"role":           user.Role,
		"status":         user.Status,
		"avatar":         user.Avatar,
	}
	if req.Password != "" {
		if len(req.Password) < 6 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "密码至少 6 位"})
			return
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "更新失败"})
			return
		}
		updates["password_hash"] = string(hash)
		user.PasswordHash = string(hash)
	}
	if err := a.DB.Model(&model.User{}).Where("id = ?", user.ID).Updates(updates).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": user})
}

// DeleteUser 删除用户（禁止删除自己与任意管理员）；事务内级联清理其文档、分享链接与项目，
// 避免孤儿分享 token 仍可匿名访问（M1）
func (a *App) DeleteUser(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	current := middleware.CurrentUser(c)
	if current != nil && current.ID == uint(id) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "不能删除当前登录账号"})
		return
	}
	var target model.User
	if err := a.DB.First(&target, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "用户不存在"})
		return
	}
	if target.Role == model.RoleAdmin {
		c.JSON(http.StatusBadRequest, gin.H{"error": "不能删除管理员账号"})
		return
	}
	var deletedDocIDs []uint
	err := a.DB.Transaction(func(tx *gorm.DB) error {
		// 子查询为原始 SQL，不受 GORM 软删作用域影响，返回该用户名下全部文档 id（含回收站），分享一次性清干净
		if err := tx.Where("document_id IN (SELECT id FROM documents WHERE owner_id = ?)", id).
			Delete(&model.Share{}).Error; err != nil {
			return err
		}
		// 物理删除前先取出该用户全部文档 id（含回收站），事务成功后从 ES 移除，杜绝孤儿
		if err := tx.Unscoped().Model(&model.Document{}).Where("owner_id = ?", id).
			Pluck("id", &deletedDocIDs).Error; err != nil {
			return err
		}
		// 销户级联为管理性清除，需 Unscoped 物理删除（否则仅软删，站内残留无主幽灵文档）
		if err := tx.Unscoped().Where("owner_id = ?", id).Delete(&model.Document{}).Error; err != nil {
			return err
		}
		if err := tx.Where("owner_id = ?", id).Delete(&model.Project{}).Error; err != nil {
			return err
		}
		// 第三方登录绑定：不清理的话，该 GitHub/Google 等账号此后再登录会一直报「绑定账号不存在」
		if err := tx.Where("user_id = ?", id).Delete(&model.OAuthIdentity{}).Error; err != nil {
			return err
		}
		// OAuth 授权服务器：本人的授权记录与其名下的第三方应用
		if err := purgeUserOAuthServerData(tx, uint(id)); err != nil {
			return err
		}
		return tx.Delete(&model.User{}, id).Error
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "删除失败"})
		return
	}
	// 文档已物理删除，从 ES 移除（否则 ES 永久残留孤儿，total 虚高、末尾整页空白）
	for _, docID := range deletedDocIDs {
		a.deindexDocAsync(docID)
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// UpdateProfile 个人信息自助修改：昵称 + 头像（仅本人，任意登录用户）
func (a *App) UpdateProfile(c *gin.Context) {
	var req struct {
		Nickname string `json:"nickname"`
		Avatar   string `json:"avatar"`
		Email    string `json:"email"`
		Phone    string `json:"phone"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数错误"})
		return
	}
	nickname := strings.TrimSpace(req.Nickname)
	avatar := strings.TrimSpace(req.Avatar)
	email := strings.ToLower(strings.TrimSpace(req.Email))
	phone := strings.TrimSpace(req.Phone)
	if nickname == "" || len([]rune(nickname)) > 64 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "昵称不能为空且不超过 64 字"})
		return
	}
	if !validAvatar(avatar) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "头像地址过长"})
		return
	}
	if email != "" && !util.ValidEmail(email) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "邮箱格式不正确"})
		return
	}
	if phone != "" && !util.ValidPhone(phone) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "手机号格式不正确"})
		return
	}
	user := middleware.CurrentUser(c)
	if user == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "未登录"})
		return
	}
	// 唯一性校验（排除自己）
	if email != "" {
		var n int64
		a.DB.Model(&model.User{}).Where("LOWER(email) = ? AND id <> ?", email, user.ID).Count(&n)
		if n > 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "该邮箱已被其他账号使用"})
			return
		}
	}
	if phone != "" {
		var n int64
		a.DB.Model(&model.User{}).Where("phone = ? AND id <> ?", phone, user.ID).Count(&n)
		if n > 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "该手机号已被其他账号使用"})
			return
		}
	}
	emailVerified := user.EmailVerified
	if email != strings.ToLower(strings.TrimSpace(user.Email)) {
		emailVerified = false // 自助改邮箱未经验证码，不可参与 OAuth 合并
	}
	if email == "" {
		emailVerified = false
	}
	if err := a.DB.Model(user).UpdateColumns(map[string]interface{}{
		"nickname":       nickname,
		"avatar":         avatar,
		"email":          email,
		"email_verified": emailVerified,
		"phone":          phone,
	}).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// UnlockUser 解除密码错误导致的登录锁定，并清零错误次数。不改变启用/禁用。
func (a *App) UnlockUser(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	var user model.User
	if err := a.DB.First(&user, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "用户不存在"})
		return
	}
	if err := a.clearLoginLock(&user); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "解锁失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ResetUserTOTP 清除动态口令密钥并作废未完成的绑定/校验票据。
func (a *App) ResetUserTOTP(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	var user model.User
	if err := a.DB.First(&user, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "用户不存在"})
		return
	}
	if err := a.DB.Model(&user).Updates(map[string]any{
		"totp_secret": "",
		"totp_epoch":  user.TOTPEpoch + 1,
	}).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "重置失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
