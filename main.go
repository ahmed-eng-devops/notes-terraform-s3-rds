package main

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
)

var db *sql.DB
var s3Client *s3.Client
var s3Bucket string

type Note struct {
	ID        int       `json:"id"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	ImageKey  *string   `json:"image_key"`
	CreatedAt time.Time `json:"created_at"`
}

func main() {
	s3Bucket = os.Getenv("S3_BUCKET")

	sslMode := os.Getenv("DB_SSLMODE")
	if sslMode == "" {
		sslMode = "disable"
	}

	connStr := fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
		os.Getenv("DB_HOST"), os.Getenv("DB_PORT"), os.Getenv("DB_USER"),
		os.Getenv("DB_PASSWORD"), os.Getenv("DB_NAME"), sslMode,
	)

	var err error
	db, err = sql.Open("pgx", connStr)
	if err != nil {
		log.Fatalf("failed to open db: %v", err)
	}

	// Retry loop: RDS / the network path might not be ready the instant this
	// container starts, so keep trying instead of crashing immediately.
	for i := 0; i < 30; i++ {
		if err = db.Ping(); err == nil {
			break
		}
		log.Printf("waiting for database... (%d/30): %v", i+1, err)
		time.Sleep(2 * time.Second)
	}
	if err != nil {
		log.Fatalf("could not connect to database after retries: %v", err)
	}
	log.Println("database connection ok")

	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS notes (
			id SERIAL PRIMARY KEY,
			title TEXT NOT NULL,
			content TEXT,
			image_key TEXT,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)
	`)
	if err != nil {
		log.Fatalf("failed to create table: %v", err)
	}

	// Loads AWS credentials the standard way: environment variables if set,
	// otherwise the EC2 instance's attached IAM role automatically. Same
	// credential chain concept as the AWS CLI / Terraform provider.
	cfg, err := awsconfig.LoadDefaultConfig(context.Background())
	if err != nil {
		log.Fatalf("failed to load AWS config: %v", err)
	}
	s3Client = s3.NewFromConfig(cfg)

	r := gin.Default()

	r.GET("/health", healthHandler)
	r.POST("/notes", createNote)
	r.GET("/notes", listNotes)
	r.GET("/notes/:id", getNote)
	r.GET("/notes/:id/image", getNoteImage)
	r.DELETE("/notes/:id", deleteNote)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8000"
	}
	log.Printf("listening on :%s", port)
	r.Run(":" + port)
}

func healthHandler(c *gin.Context) {
	if err := db.Ping(); err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "error", "database": "unreachable"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "database": "ok"})
}

func createNote(c *gin.Context) {
	title := c.PostForm("title")
	content := c.PostForm("content")
	if title == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "title is required"})
		return
	}

	var imageKey *string

	file, header, err := c.Request.FormFile("image")
	if err == nil {
		defer file.Close()
		key := fmt.Sprintf("%s-%s", uuid.New().String(), header.Filename)

		_, err = s3Client.PutObject(c.Request.Context(), &s3.PutObjectInput{
			Bucket: aws.String(s3Bucket),
			Key:    aws.String(key),
			Body:   file,
		})
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to upload image: " + err.Error()})
			return
		}
		imageKey = &key
	}

	var note Note
	err = db.QueryRow(
		`INSERT INTO notes (title, content, image_key) VALUES ($1, $2, $3)
		 RETURNING id, title, content, image_key, created_at`,
		title, content, imageKey,
	).Scan(&note.ID, &note.Title, &note.Content, &note.ImageKey, &note.CreatedAt)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusCreated, note)
}

func listNotes(c *gin.Context) {
	rows, err := db.Query(`SELECT id, title, content, image_key, created_at FROM notes ORDER BY id DESC`)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer rows.Close()

	notes := []Note{}
	for rows.Next() {
		var n Note
		if err := rows.Scan(&n.ID, &n.Title, &n.Content, &n.ImageKey, &n.CreatedAt); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		notes = append(notes, n)
	}
	c.JSON(http.StatusOK, notes)
}

func getNote(c *gin.Context) {
	id := c.Param("id")
	var n Note
	err := db.QueryRow(
		`SELECT id, title, content, image_key, created_at FROM notes WHERE id = $1`, id,
	).Scan(&n.ID, &n.Title, &n.Content, &n.ImageKey, &n.CreatedAt)
	if err == sql.ErrNoRows {
		c.JSON(http.StatusNotFound, gin.H{"error": "note not found"})
		return
	} else if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, n)
}

func getNoteImage(c *gin.Context) {
	id := c.Param("id")
	var imageKey *string
	err := db.QueryRow(`SELECT image_key FROM notes WHERE id = $1`, id).Scan(&imageKey)
	if err == sql.ErrNoRows {
		c.JSON(http.StatusNotFound, gin.H{"error": "note not found"})
		return
	} else if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if imageKey == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "this note has no image"})
		return
	}

	out, err := s3Client.GetObject(c.Request.Context(), &s3.GetObjectInput{
		Bucket: aws.String(s3Bucket),
		Key:    imageKey,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch image: " + err.Error()})
		return
	}
	defer out.Body.Close()

	c.Status(http.StatusOK)
	if out.ContentType != nil {
		c.Header("Content-Type", *out.ContentType)
	}
	io.Copy(c.Writer, out.Body)
}

func deleteNote(c *gin.Context) {
	id := c.Param("id")

	var imageKey *string
	err := db.QueryRow(`SELECT image_key FROM notes WHERE id = $1`, id).Scan(&imageKey)
	if err == sql.ErrNoRows {
		c.JSON(http.StatusNotFound, gin.H{"error": "note not found"})
		return
	} else if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	if imageKey != nil {
		_, _ = s3Client.DeleteObject(c.Request.Context(), &s3.DeleteObjectInput{
			Bucket: aws.String(s3Bucket),
			Key:    imageKey,
		})
	}

	_, err = db.Exec(`DELETE FROM notes WHERE id = $1`, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "deleted"})
}
