# Notes App — Terraform + S3 + RDS

My third DevOps practice project. This one is about learning **Terraform** — writing AWS infrastructure as code instead of creating it by hand in the console.

## What I built

- A Notes API (Go + Gin) that lets you create notes with an optional image
- AWS infrastructure provisioned entirely with Terraform:
  - A custom VPC with public and private subnets
  - RDS PostgreSQL (in the private subnets, not public)
  - S3 bucket for storing uploaded images
  - An IAM role attached to the EC2 instance, so the app can access S3 without any AWS keys stored on the server
  - EC2 instance to run the app
- Deployed manually onto the EC2 instance (no CI/CD pipeline this time — that was already covered in my previous project)

## Tech stack

- Go + Gin
- PostgreSQL (RDS)
- AWS S3
- Docker
- Terraform

## Architecture

```mermaid
flowchart LR
    User[User] -->|HTTP :8000| EC2[EC2 instance<br/>Go + Gin app]
    EC2 -->|private subnet traffic| RDS[(RDS PostgreSQL<br/>private subnet)]
    EC2 -->|via IAM role, no stored keys| S3[(S3 bucket<br/>note images)]

    subgraph VPC
        subgraph "Public subnet"
            EC2
        end
        subgraph "Private subnets"
            RDS
        end
    end
```

All of this (VPC, subnets, security groups, RDS, S3, IAM role, EC2) is created by Terraform in one `terraform apply` — nothing was clicked together manually in the AWS console.

## Note on project structure

The Terraform files live in a separate folder on my machine, not in this repo. Terraform reads every `.tf` file in its working directory, so keeping infra code and app code separate avoids conflicts — this is also how it's usually done in real projects.

## Running locally

```
docker compose up -d
curl http://localhost:8000/health
```

(Copy `.env.example` to `.env` first.)
