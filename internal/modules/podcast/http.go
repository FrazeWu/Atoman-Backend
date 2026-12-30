package podcast

import (
	"atoman/internal/handlers"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func RegisterRoutes(router *gin.Engine, db *gorm.DB, s3Client *s3.Client) {
	handlers.SetupPodcastRoutes(router, db, s3Client)
}
