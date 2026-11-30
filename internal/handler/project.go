package handler

import (
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"doc-share/internal/database"
	"doc-share/internal/middleware"
	"doc-share/internal/model"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ProjectsPage 项目列表页：自己的项目 + 所参与的项目（带角色标签），admin 看全部。
// 支持筛选：项目名称（模糊）、项目拥有者（用户名/昵称模糊）、关联范围（我拥有的/我参与的）
func (a *App) ProjectsPage(c *gin.Context) {
	user := middleware.CurrentUser(c)
	q := strings.TrimSpace(c.Query("q"))
	owner := strings.TrimSpace(c.Query("owner"))
	scope := c.Query("scope") // "" | mine | joined
	pg := parseWebPage(c)

	// 参与的项目及角色（admin 天然全可见，无需回填角色）
	roleByPid := make(map[uint]string)
	memberPids := make([]uint, 0)
	if user != nil {
		var ms []model.ProjectMember
		a.DB.Where("user_id = ?", user.ID).Find(&ms)
		for _, m := range ms {
			roleByPid[m.ProjectID] = m.Role
			memberPids = append(memberPids, m.ProjectID)
		}
	}

	tx := a.DB.Model(&model.Project{})
	if user != nil && !user.IsAdmin() {
		if len(memberPids) > 0 {
			tx = tx.Where("owner_id = ? OR id IN ?", user.ID, memberPids)
		} else {
			tx = tx.Where("owner_id = ?", user.ID)
		}
	}
	// 名称模糊筛选
	if q != "" {
		tx = tx.Where("name "+database.LikeOp(a.DB)+" ?", "%"+q+"%")
	}
	// 拥有者筛选（用户名/昵称模糊）
	if owner != "" {
		like := "%" + owner + "%"
		op := database.LikeOp(a.DB)
		tx = tx.Where("owner_id IN (SELECT id FROM users WHERE username "+op+" ? OR nickname "+op+" ?)", like, like)
	}
	// 关联范围：我拥有的 / 我参与的（他人项目）
	if user != nil && scope == "mine" {
		tx = tx.Where("owner_id = ?", user.ID)
	} else if user != nil && scope == "joined" {
		if len(memberPids) > 0 {
			tx = tx.Where("owner_id <> ? AND id IN ?", user.ID, memberPids)
		} else {
			tx = tx.Where("1 = 0")
		}
	}
	var total int64
	tx.Count(&total)
	pg = pg.withTotal(total)

	var projects []model.Project
	tx.Preload("Owner").Order("updated_at desc").Offset(pg.Offset).Limit(pg.Size).Find(&projects)

	// 回填当前页项目的文档数与成员角色（与文档列表可见范围一致：自己的 ∪ 参与项目内的）
	pageIDs := make([]uint, len(projects))
	for i := range projects {
		pageIDs[i] = projects[i].ID
	}
	countMap := make(map[uint]int64, len(pageIDs))
	memberMap := make(map[uint]int64, len(pageIDs))
	if len(pageIDs) > 0 {
		var counts []struct {
			K   uint
			Cnt int64
		}
		cntTx := a.DB.Model(&model.Document{}).Select("project_id AS k, COUNT(*) AS cnt").
			Where("project_id IN ?", pageIDs)
		if user != nil && !user.IsAdmin() {
			if len(roleByPid) > 0 {
				pids := make([]uint, 0, len(roleByPid))
				for pid := range roleByPid {
					pids = append(pids, pid)
				}
				cntTx = cntTx.Where("owner_id = ? OR project_id IN ?", user.ID, pids)
			} else {
				cntTx = cntTx.Where("owner_id = ?", user.ID)
			}
		}
		cntTx.Group("project_id").Scan(&counts)
		for _, row := range counts {
			countMap[row.K] = row.Cnt
		}
		var mcounts []struct {
			K   uint
			Cnt int64
		}
		a.DB.Model(&model.ProjectMember{}).Select("project_id AS k, COUNT(*) AS cnt").
			Where("project_id IN ?", pageIDs).Group("project_id").Scan(&mcounts)
		for _, row := range mcounts {
			memberMap[row.K] = row.Cnt
		}
	}
	for i := range projects {
		projects[i].DocCount = countMap[projects[i].ID]
		// 成员数包含属主（属主不在 project_members 表中，固定 +1）
		projects[i].MemberCount = memberMap[projects[i].ID] + 1
		projects[i].Role = roleByPid[projects[i].ID]
	}

	extra := ""
	if q != "" {
		extra += "&q=" + url.QueryEscape(q)
	}
	if owner != "" {
		extra += "&owner=" + url.QueryEscape(owner)
	}
	if scope != "" {
		extra += "&scope=" + url.QueryEscape(scope)
	}
	data := gin.H{
		"title":    "项目管理",
		"projects": projects,
		"q":        q,
		"owner":    owner,
		"scope":    scope,
	}
	for k, v := range pagerFields(pg, "/console/projects", extra) {
		data[k] = v
	}
	a.render(c, "projects.html", data)
}

type projectReq struct {
	Name        string `json:"name" form:"name"`
	Description string `json:"description" form:"description"`
}

// loadProject 按 id 加载项目并做所有权校验
func (a *App) loadProject(c *gin.Context) *model.Project {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": errProjIDBad})
		return nil
	}
	var project model.Project
	if err := a.DB.First(&project, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": errProjNotFound})
		return nil
	}
	if user := middleware.CurrentUser(c); user != nil && !user.IsAdmin() && project.OwnerID != user.ID {
		c.JSON(http.StatusForbidden, gin.H{"error": errProjForbidden})
		return nil
	}
	return &project
}

// checkProjectReq 名称/描述长度校验（与 DB 列宽对齐，rune 计数）
func checkProjectReq(req *projectReq) (string, string, string) {
	name := strings.TrimSpace(req.Name)
	desc := strings.TrimSpace(req.Description)
	if name == "" {
		return "", "", "项目名称不能为空"
	}
	if len([]rune(name)) > 100 {
		return "", "", "项目名称不能超过 100 字"
	}
	if len([]rune(desc)) > 500 {
		return "", "", "项目描述不能超过 500 字"
	}
	return name, desc, ""
}

// ListProjectDocs 项目内文档列表（属主/管理员/项目成员）：GET /console/api/projects/:id/docs
func (a *App) ListProjectDocs(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	var project model.Project
	if err := a.DB.First(&project, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "项目不存在"})
		return
	}
	user := middleware.CurrentUser(c)
	allowed := user != nil && (user.IsAdmin() || project.OwnerID == user.ID)
	if !allowed && user != nil {
		var n int64
		a.DB.Model(&model.ProjectMember{}).Where("project_id = ? AND user_id = ?", project.ID, user.ID).Count(&n)
		allowed = n > 0
	}
	if !allowed {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权查看该项目"})
		return
	}
	pg := parseWebPage(c)
	tx := a.DB.Model(&model.Document{}).Where("project_id = ?", project.ID)
	var total int64
	tx.Count(&total)
	pg = pg.withTotal(total)
	var docs []model.Document
	tx.Select("id", "title", "is_shared", "updated_at").
		Order("updated_at desc").Offset(pg.Offset).Limit(pg.Size).Find(&docs)
	c.JSON(http.StatusOK, gin.H{
		"docs": docs, "page": pg.Page, "size": pg.Size, "total": pg.Total, "total_pages": pg.TotalPages,
	})
}

// CreateProject 新建项目
func (a *App) CreateProject(c *gin.Context) {
	var req projectReq
	name, desc, errMsg := "", "", ""
	if err := c.ShouldBindJSON(&req); err != nil {
		name, desc, errMsg = "", "", "参数错误"
	} else {
		name, desc, errMsg = checkProjectReq(&req)
	}
	if errMsg != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": errMsg})
		return
	}
	user := middleware.CurrentUser(c)
	project := model.Project{
		Name:        name,
		Description: desc,
		OwnerID:     user.ID,
	}
	if err := a.DB.Create(&project).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": errCreateFail})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": project})
}

// UpdateProject 修改项目
func (a *App) UpdateProject(c *gin.Context) {
	project := a.loadProject(c)
	if project == nil {
		return
	}
	var req projectReq
	name, desc, errMsg := "", "", ""
	if err := c.ShouldBindJSON(&req); err != nil {
		name, desc, errMsg = "", "", "参数错误"
	} else {
		name, desc, errMsg = checkProjectReq(&req)
	}
	if errMsg != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": errMsg})
		return
	}
	project.Name = name
	project.Description = desc
	if err := a.DB.Save(project).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": errUpdateFail})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": project})
}

// DeleteProject 删除项目；其下文档回到未分组（不级联删文档），成员关系一并清理
func (a *App) DeleteProject(c *gin.Context) {
	project := a.loadProject(c)
	if project == nil {
		return
	}
	if err := a.purgeProject(project); err != nil {
		log.Printf("[project] 删除项目失败 project=%d: %v", project.ID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": errDeleteFail})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// purgeProject 删除项目并把其下文档（含回收站）退回未分组，同时清成员、项目分享与访问申请。
func (a *App) purgeProject(project *model.Project) error {
	var affectedDocIDs []uint
	err := a.DB.Transaction(func(tx *gorm.DB) error {
		// 先取出受影响的文档 id（含回收站），事务成功后批量 reindex，避免 ES 副本残留旧 project_id
		if err := tx.Unscoped().Model(&model.Document{}).Where("project_id = ?", project.ID).
			Pluck("id", &affectedDocIDs).Error; err != nil {
			return err
		}
		// Unscoped：回收站内文档也需脱离本项目，否则还原后残留指向已删项目的悬挂 project_id。
		// 用 Update（而非 UpdateColumn）：同步刷新 updated_at，让 ES 增量同步水位能捕获这批变更
		if err := tx.Unscoped().Model(&model.Document{}).Where("project_id = ?", project.ID).
			Update("project_id", 0).Error; err != nil {
			return err
		}
		if err := tx.Where("project_id = ?", project.ID).Delete(&model.ProjectMember{}).Error; err != nil {
			return err
		}
		// 项目分享与项目级访问申请一并清理：残留的 ProjectShare 会让 /ps/:token
		// 继续指向已删项目，且 project_id 被新项目复用后，旧 token 可越权访问新项目
		if err := tx.Where("project_id = ?", project.ID).Delete(&model.ProjectShare{}).Error; err != nil {
			return err
		}
		if err := tx.Where("project_id = ?", project.ID).Delete(&model.ShareAccessRequest{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.Project{}, project.ID).Error
	})
	if err != nil {
		return err
	}
	for _, id := range affectedDocIDs {
		a.reindexDocAsync(id)
	}
	return nil
}

// LeaveProject 成员退出项目：DELETE /console/api/projects/:id/members/me
// 仅项目成员本人可退出；创建者不能退出（拥有该项目，需走删除）
func (a *App) LeaveProject(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	var project model.Project
	if err := a.DB.First(&project, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "项目不存在"})
		return
	}
	user := middleware.CurrentUser(c)
	if user == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "未登录"})
		return
	}
	if project.OwnerID == user.ID {
		c.JSON(http.StatusBadRequest, gin.H{"error": "创建者不能退出自己的项目，如不需要可直接删除项目"})
		return
	}
	res := a.DB.Where("project_id = ? AND user_id = ?", project.ID, user.ID).Delete(&model.ProjectMember{})
	if res.Error != nil || res.RowsAffected == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "你不是该项目成员"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// UserOptions 成员选择器搜索：按用户名/昵称模糊匹配启用用户。
// 任意登录用户可用，仅暴露 id/用户名/昵称；必须带搜索词且一次最多 20 条，避免全量枚举账号
func (a *App) UserOptions(c *gin.Context) {
	q := strings.TrimSpace(c.Query("q"))
	out := []gin.H{}
	if q != "" {
		like := "%" + q + "%"
		var us []model.User
		op := database.LikeOp(a.DB)
		a.DB.Where("status = ? AND (username "+op+" ? OR nickname "+op+" ?)", model.StatusEnabled, like, like).
			Order("username asc").Limit(20).Find(&us)
		for _, u := range us {
			out = append(out, gin.H{"id": u.ID, "username": u.Username, "nickname": u.DisplayName()})
		}
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// ProjectMemberOptions 项目成员选择器（属主 + 成员）：支持 q 过滤，exclude 排除用户 ID。
// 可读范围同 ListProjectMembers；供文档转让等场景复用。
func (a *App) ProjectMemberOptions(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	var project model.Project
	if err := a.DB.First(&project, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "项目不存在"})
		return
	}
	user := middleware.CurrentUser(c)
	allowed := user != nil && (user.IsAdmin() || project.OwnerID == user.ID)
	if !allowed && user != nil {
		var n int64
		a.DB.Model(&model.ProjectMember{}).Where("project_id = ? AND user_id = ?", project.ID, user.ID).Count(&n)
		allowed = n > 0
	}
	if !allowed {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权查看该项目"})
		return
	}

	q := strings.TrimSpace(c.Query("q"))
	excludeID, _ := strconv.Atoi(c.Query("exclude"))

	var ms []model.ProjectMember
	a.DB.Where("project_id = ? AND user_id <> ?", project.ID, project.OwnerID).Find(&ms)
	ids := make([]uint, 0, len(ms)+1)
	ids = append(ids, project.OwnerID)
	for _, m := range ms {
		ids = append(ids, m.UserID)
	}
	if len(ids) == 0 {
		c.JSON(http.StatusOK, gin.H{"data": []gin.H{}})
		return
	}

	tx := a.DB.Where("id IN ? AND status = ?", ids, model.StatusEnabled)
	if excludeID > 0 {
		tx = tx.Where("id <> ?", excludeID)
	}
	if q != "" {
		like := "%" + q + "%"
		op := database.LikeOp(a.DB)
		tx = tx.Where("username "+op+" ? OR nickname "+op+" ?", like, like)
	}
	var us []model.User
	// 转让弹窗按完整列表展示；项目成员通常不多，放宽到 200，避免静默截断
	tx.Order("username asc").Limit(200).Find(&us)
	out := make([]gin.H, 0, len(us))
	for _, u := range us {
		out = append(out, gin.H{"id": u.ID, "username": u.Username, "nickname": u.DisplayName()})
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// ---- 项目成员 ----

type memberView struct {
	ID         uint   `json:"id"` // 成员记录 ID
	UserID     uint   `json:"user_id"`
	Username   string `json:"username"`
	Nickname   string `json:"nickname"`
	Avatar     string `json:"avatar"`
	Email      string `json:"email"`       // 后端脱敏
	Phone      string `json:"phone"`       // 后端脱敏
	LastActive string `json:"last_active"` // 最近活跃，空表示无
	Role       string `json:"role"`
}

// ListProjectMembers 成员列表（属主/管理员/项目成员均可读；增删改仍属主/管理员）
func (a *App) ListProjectMembers(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	var project model.Project
	if err := a.DB.First(&project, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "项目不存在"})
		return
	}
	user := middleware.CurrentUser(c)
	allowed := user != nil && (user.IsAdmin() || project.OwnerID == user.ID)
	if !allowed && user != nil {
		var n int64
		a.DB.Model(&model.ProjectMember{}).Where("project_id = ? AND user_id = ?", project.ID, user.ID).Count(&n)
		allowed = n > 0
	}
	if !allowed {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权查看该项目"})
		return
	}
	pg := parseWebPage(c)

	var memberCount int64
	a.DB.Model(&model.ProjectMember{}).
		Where("project_id = ? AND user_id <> ?", project.ID, project.OwnerID).Count(&memberCount)
	total := memberCount + 1 // 属主固定占一行
	pg = pg.withTotal(total)

	// 整表逻辑：offset=0 时首行属主 + 后续成员；否则从成员表 Offset(offset-1)
	needOwner := pg.Offset == 0
	memberLimit := pg.Size
	memberOffset := pg.Offset
	if needOwner {
		memberLimit = pg.Size - 1
		memberOffset = 0
	} else {
		memberOffset = pg.Offset - 1
	}

	var ms []model.ProjectMember
	if memberLimit > 0 {
		a.DB.Where("project_id = ? AND user_id <> ?", project.ID, project.OwnerID).
			Order("created_at asc").Offset(memberOffset).Limit(memberLimit).Find(&ms)
	}

	ids := make([]uint, 0, len(ms)+1)
	for _, m := range ms {
		ids = append(ids, m.UserID)
	}
	ids = append(ids, project.OwnerID)
	users := map[uint]model.User{}
	if len(ids) > 0 {
		var us []model.User
		a.DB.Where("id IN ?", ids).Find(&us)
		for _, u := range us {
			users[u.ID] = u
		}
	}
	fillView := func(v *memberView, userID uint) {
		if u, ok := users[userID]; ok {
			v.Username, v.Nickname = u.Username, u.DisplayName()
			v.Avatar = u.Avatar
			v.Email = u.MaskedEmail()
			v.Phone = u.MaskedPhone()
			if u.LastActiveAt != nil {
				v.LastActive = u.LastActiveAt.Format("2006-01-02 15:04")
			}
		}
	}
	views := make([]memberView, 0, pg.Size)
	if needOwner {
		if u, ok := users[project.OwnerID]; ok {
			v := memberView{UserID: u.ID, Role: "owner"}
			fillView(&v, u.ID)
			views = append(views, v)
		}
	}
	for _, m := range ms {
		v := memberView{ID: m.ID, UserID: m.UserID, Role: m.Role}
		fillView(&v, m.UserID)
		views = append(views, v)
	}
	c.JSON(http.StatusOK, gin.H{
		"members": views, "page": pg.Page, "size": pg.Size, "total": pg.Total, "total_pages": pg.TotalPages,
	})
}

// AddProjectMember 添加成员 {user_id, role}
func (a *App) AddProjectMember(c *gin.Context) {
	project := a.loadProject(c)
	if project == nil {
		return
	}
	var req struct {
		UserID uint   `json:"user_id"`
		Role   string `json:"role"`
	}
	if err := c.ShouldBind(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": errParam})
		return
	}
	if req.Role != model.MemberRoleView && req.Role != model.MemberRoleEdit {
		c.JSON(http.StatusBadRequest, gin.H{"error": "角色非法"})
		return
	}
	var u model.User
	if err := a.DB.Where("id = ? AND status = ?", req.UserID, model.StatusEnabled).First(&u).Error; err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "用户不存在或已禁用"})
		return
	}
	if u.ID == project.OwnerID {
		c.JSON(http.StatusBadRequest, gin.H{"error": "项目所有者无需添加为成员"})
		return
	}
	m := model.ProjectMember{ProjectID: project.ID, UserID: req.UserID, Role: req.Role}
	if err := a.DB.Create(&m).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "该用户已是项目成员"})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": errCreateFail})
		}
		return
	}
	a.notifyProjectMemberAdded(project, m.UserID, m.Role)
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"id": m.ID, "user_id": m.UserID, "username": u.Username, "nickname": u.DisplayName(), "role": m.Role}})
}

// loadMember 加载本项目下的成员记录，找不到写 404
func (a *App) loadMember(c *gin.Context, projectID uint) *model.ProjectMember {
	mid, _ := strconv.Atoi(c.Param("mid"))
	var m model.ProjectMember
	if mid <= 0 || a.DB.Where("id = ? AND project_id = ?", mid, projectID).First(&m).Error != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "成员不存在"})
		return nil
	}
	return &m
}

// UpdateProjectMember 修改成员角色 {role}
func (a *App) UpdateProjectMember(c *gin.Context) {
	project := a.loadProject(c)
	if project == nil {
		return
	}
	m := a.loadMember(c, project.ID)
	if m == nil {
		return
	}
	var req struct {
		Role string `json:"role"`
	}
	if err := c.ShouldBind(&req); err != nil || (req.Role != model.MemberRoleView && req.Role != model.MemberRoleEdit) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "角色非法"})
		return
	}
	m.Role = req.Role
	if err := a.DB.Model(m).Update("role", m.Role).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": errUpdateFail})
		return
	}
	a.notifyProjectMemberRole(project, m.UserID, m.Role)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// RemoveProjectMember 移除成员
func (a *App) RemoveProjectMember(c *gin.Context) {
	project := a.loadProject(c)
	if project == nil {
		return
	}
	m := a.loadMember(c, project.ID)
	if m == nil {
		return
	}
	uid := m.UserID
	if err := a.DB.Delete(m).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": errDeleteFail})
		return
	}
	a.notifyProjectMemberRemoved(project, uid)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
