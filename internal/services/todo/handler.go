package todo

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	apperrors "github.com/mmycin/goforge/core/errors"
	"github.com/mmycin/goforge/core/validator"
)

type TodoHandler struct {
	service *TodoService
}

func NewTodoHandler(service *TodoService) *TodoHandler {
	return &TodoHandler{service: service}
}

func handleServiceError(c *gin.Context, err error, fallbackMsg string) {
	var appErr *apperrors.AppError
	if errors.As(err, &appErr) {
		_ = c.Error(appErr)
		return
	}
	_ = c.Error(apperrors.ErrInternalServer(fallbackMsg).Wrap(err))
}

// GetAll returns every todo item.
func (h *TodoHandler) GetAll(c *gin.Context) {
	todos, err := h.service.GetAll(c.Request.Context())
	if err != nil {
		handleServiceError(c, err, "failed to retrieve todos")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"message": "Data retrieved All",
		"data":    todos,
	})
}

// GetByID returns a single todo by its numeric ID.
func (h *TodoHandler) GetByID(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.ParseUint(idStr, 10, 32)
	if err != nil {
		_ = c.Error(apperrors.ErrBadRequest("id must be a positive integer").Wrap(err))
		return
	}

	todo, err := h.service.GetByID(c.Request.Context(), uint(id))
	if err != nil {
		handleServiceError(c, err, "failed to retrieve todo")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"message": "Detail retrieved",
		"data":    todo,
	})
}

// CreateTodoRequest is the expected JSON body for creating a todo.
type CreateTodoRequest struct {
	Title       string `json:"title"       validate:"required,min=1,max=255"`
	Description string `json:"description" validate:"required,min=1,max=255"`
}

// Create creates a new todo item.
func (h *TodoHandler) Create(c *gin.Context) {
	var req CreateTodoRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		_ = c.Error(apperrors.ErrBadRequest("invalid request body").Wrap(err))
		return
	}

	if appErr := validator.Validate(req); appErr != nil {
		_ = c.Error(appErr)
		return
	}

	todo, err := h.service.Create(c.Request.Context(), req.Title, req.Description)
	if err != nil {
		handleServiceError(c, err, "failed to create todo")
		return
	}
	c.JSON(http.StatusCreated, gin.H{
		"message": "Todo created",
		"data":    todo,
	})
}

// UpdateTodoRequest is the expected JSON body for updating a todo.
type UpdateTodoRequest struct {
	Title       string `json:"title"       validate:"required,min=1,max=255"`
	Description string `json:"description" validate:"required,min=1,max=255"`
}

// Update updates an existing todo item.
func (h *TodoHandler) Update(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.ParseUint(idStr, 10, 32)
	if err != nil {
		_ = c.Error(apperrors.ErrBadRequest("id must be a positive integer").Wrap(err))
		return
	}

	var req UpdateTodoRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		_ = c.Error(apperrors.ErrBadRequest("invalid request body").Wrap(err))
		return
	}

	if appErr := validator.Validate(req); appErr != nil {
		_ = c.Error(appErr)
		return
	}

	todo, err := h.service.Update(c.Request.Context(), uint(id), req.Title, req.Description)
	if err != nil {
		handleServiceError(c, err, "failed to update todo")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"message": "Todo updated",
		"data":    todo,
	})
}

// Delete removes a todo item by ID.
func (h *TodoHandler) Delete(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.ParseUint(idStr, 10, 32)
	if err != nil {
		_ = c.Error(apperrors.ErrBadRequest("id must be a positive integer").Wrap(err))
		return
	}

	if err := h.service.Delete(c.Request.Context(), uint(id)); err != nil {
		handleServiceError(c, err, "failed to delete todo")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"message": "Todo deleted",
	})
}
