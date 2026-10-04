package runner

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

type DockerRunner struct{}

func NewDockerRunner() *DockerRunner {
	return &DockerRunner{}
}

// validAppName garante que o nome só contém chars seguras (previne path traversal)
var validAppName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]+$`)

// blockedNames são nomes que nunca podem ser usados, mesmo que passem na regex.
// Previne colisão com paths/arquivos críticos do SO.
var blockedNames = map[string]bool{
	"": true, ".": true, "..": true,
	"root": true, "etc": true, "bin": true, "sbin": true, "usr": true,
	"var": true, "tmp": true, "dev": true, "proc": true, "sys": true,
	"boot": true, "lib": true, "lib64": true, "opt": true, "srv": true,
	"run": true, "home": true, "docker": true, "init": true,
}

// DeployOptions agrupa os parâmetros opcionais de deploy
type DeployOptions struct {
	Domain        string
	EnableSSL     bool
	ContainerPort int
}

// Deploy clona o repo, builda, sobe o container e (opcionalmente) configura Nginx+SSL
func (r *DockerRunner) Deploy(ctx context.Context, appName, repoURL, commitSHA string, opts *DeployOptions) error {
	// 0. Sanitize app name (previne path traversal + nomes reservados)
	if !validAppName.MatchString(appName) {
		return fmt.Errorf("nome do app inválido: %s (apenas alfanumérico, ponto, hífen, underscore)", appName)
	}
	if blockedNames[strings.ToLower(appName)] {
		return fmt.Errorf("nome do app bloqueado: %s (nome reservado do sistema)", appName)
	}

	if opts == nil {
		opts = &DeployOptions{ContainerPort: 8080}
	}
	if opts.ContainerPort <= 0 || opts.ContainerPort > 65535 {
		opts.ContainerPort = 8080
	}

	// Busca e verifica o objeto imutável aprovado. A branch pode avançar.
	if !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(commitSHA) {
		return fmt.Errorf("SHA inválido")
	}
	if !strings.HasPrefix(repoURL, "https://github.com/") || !strings.HasSuffix(repoURL, ".git") {
		return fmt.Errorf("repositório não permitido")
	}
	workDir, err := os.MkdirTemp("", "bastiondeploy-"+appName+"-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(workDir)
	if err := checkoutExact(ctx, workDir, repoURL, commitSHA); err != nil {
		return err
	}

	// 3. Gera Dockerfile automático se não existir
	dockerfilePath := filepath.Join(workDir, "Dockerfile")
	if _, err := os.Stat(dockerfilePath); os.IsNotExist(err) {
		log.Printf("📝 Dockerfile não encontrado, gerando automaticamente para %s", appName)
		if err := generateDockerfile(workDir, appName); err != nil {
			return fmt.Errorf("erro ao gerar Dockerfile: %w", err)
		}
	}

	// 4. Build da imagem
	imageName := fmt.Sprintf("bastiondeploy-%s:latest", appName)
	log.Printf("🔨 Buildando imagem %s", imageName)
	if err := run(ctx, "docker", "build", "-t", imageName, workDir); err != nil {
		return fmt.Errorf("docker build falhou: %w", err)
	}

	// 5. Para container antigo se existir
	containerName := fmt.Sprintf("app-%s", appName)
	run(ctx, "docker", "stop", containerName)
	run(ctx, "docker", "rm", containerName)

	// 6. Sobe o novo container
	log.Printf("▶️  Subindo container %s (porta %d:%d)", containerName, opts.ContainerPort, opts.ContainerPort)
	if err := run(ctx, "docker", "run", "-d",
		"--name", containerName,
		"--restart", "unless-stopped",
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", opts.ContainerPort, opts.ContainerPort),
		imageName,
	); err != nil {
		return fmt.Errorf("docker run falhou: %w", err)
	}

	return nil
}

func checkoutExact(ctx context.Context, workDir, repoURL, commitSHA string) error {
	if err := run(ctx, "git", "-C", workDir, "init"); err != nil {
		return err
	}
	if err := run(ctx, "git", "-C", workDir, "remote", "add", "origin", repoURL); err != nil {
		return err
	}
	if err := run(ctx, "git", "-C", workDir, "fetch", "--depth=1", "origin", commitSHA); err != nil {
		return fmt.Errorf("SHA aprovado não encontrado: %w", err)
	}
	if err := run(ctx, "git", "-C", workDir, "checkout", "--detach", "FETCH_HEAD"); err != nil {
		return err
	}
	head, err := exec.CommandContext(ctx, "git", "-C", workDir, "rev-parse", "HEAD").Output()
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(head)) != commitSHA {
		return fmt.Errorf("HEAD difere do SHA aprovado")
	}
	return nil
}

// generateDockerfile detecta a linguagem e gera um Dockerfile básico
func generateDockerfile(workDir, appName string) error {
	var content string

	switch {
	case fileExists(filepath.Join(workDir, "package.json")):
		content = `FROM node:20-alpine
WORKDIR /app
COPY package*.json ./
RUN npm install
COPY . .
EXPOSE 8080
RUN npm run build 2>/dev/null || true
CMD ["node", "index.js"]`

	case fileExists(filepath.Join(workDir, "requirements.txt")):
		content = `FROM python:3.12-slim
WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY . .
EXPOSE 8080
CMD ["python", "-m", "uvicorn", "main:app", "--host", "0.0.0.0", "--port", "8080"]`

	case fileExists(filepath.Join(workDir, "go.mod")):
		content = `FROM golang:1.22-alpine AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -o app ./cmd/...

FROM alpine:latest
COPY --from=builder /app/app .
EXPOSE 8080
CMD ["./app"]`

	default:
		content = `FROM alpine:latest
COPY . /app
WORKDIR /app
CMD ["sh", "-c", "echo 'App running'"]`
	}

	return os.WriteFile(filepath.Join(workDir, "Dockerfile"), []byte(content), 0644)
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return !os.IsNotExist(err)
}

// run executa um comando e loga o output
func run(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = log.Writer()
	cmd.Stderr = log.Writer()
	return cmd.Run()
}
