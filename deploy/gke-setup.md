# GKE + GitHub Actions CI/CD One-Time Setup Guide

This guide sets up **keyless Workload Identity Federation (OIDC)** between `github.com/dhwajgovil/go-grid-api` and Google Cloud so GitHub Actions can push container images to Artifact Registry and deploy to GKE without storing any long-lived JSON keys.

---

## 1. Set Environment Variables (Run Locally with `gcloud`)

```bash
export GCP_PROJECT_ID="your-gcp-project-id"
export GCP_REGION="us-central1"
export ARTIFACT_REPO="finance-reporting"
export GKE_CLUSTER_NAME="finance-reporting-gke"
export GITHUB_REPO="dhwajgovil/go-grid-api"

gcloud config set project "$GCP_PROJECT_ID"
export GCP_PROJECT_NUMBER=$(gcloud projects describe "$GCP_PROJECT_ID" --format="value(projectNumber)")
```

## 2. Enable Required GCP APIs

```bash
gcloud services enable \
  container.googleapis.com \
  artifactregistry.googleapis.com \
  iamcredentials.googleapis.com \
  cloudresourcemanager.googleapis.com
```

## 3. Create Artifact Registry Repository

```bash
gcloud artifacts repositories create "$ARTIFACT_REPO" \
  --repository-format=docker \
  --location="$GCP_REGION" \
  --description="Trial Balance Go API and React Web containers"
```

## 4. Create GKE Autopilot Cluster

GKE Autopilot automatically enables **Workload Identity**, manages node pools, and scales smoothly with our `HorizontalPodAutoscaler` (`3–20` API pods, `2–10` Web pods) for up to 3,000 peak concurrent users:

```bash
gcloud container clusters create-auto "$GKE_CLUSTER_NAME" \
  --region="$GCP_REGION"
```

## 5. Configure GitHub Actions Workload Identity Federation (Keyless Auth)

```bash
# 1. Create the deployer GCP Service Account
gcloud iam service-accounts create github-gke-deployer \
  --display-name="GitHub Actions GKE Deployer"

export DEPLOYER_SA="github-gke-deployer@${GCP_PROJECT_ID}.iam.gserviceaccount.com"

# 2. Grant least-privilege IAM roles (push images + deploy to GKE)
gcloud projects add-iam-policy-binding "$GCP_PROJECT_ID" \
  --member="serviceAccount:${DEPLOYER_SA}" \
  --role="roles/artifactregistry.writer"

gcloud projects add-iam-policy-binding "$GCP_PROJECT_ID" \
  --member="serviceAccount:${DEPLOYER_SA}" \
  --role="roles/container.developer"

# 3. Create Workload Identity Pool & GitHub OIDC Provider
gcloud iam workload-identity-pools create "github-pool" \
  --location="global" \
  --display-name="GitHub Actions Pool"

gcloud iam workload-identity-pools providers create-oidc "github-provider" \
  --location="global" \
  --workload-identity-pool="github-pool" \
  --display-name="GitHub OIDC Provider" \
  --issuer-uri="https://token.actions.githubusercontent.com" \
  --attribute-mapping="google.subject=assertion.sub,attribute.repository=assertion.repository,attribute.ref=assertion.ref" \
  --attribute-condition="assertion.repository == '${GITHUB_REPO}'"

# 4. Allow ONLY this GitHub repo to impersonate the deployer SA
gcloud iam service-accounts add-iam-policy-binding "$DEPLOYER_SA" \
  --role="roles/iam.workloadIdentityUser" \
  --member="principalSet://iam.googleapis.com/projects/${GCP_PROJECT_NUMBER}/locations/global/workloadIdentityPools/github-pool/attribute.repository/${GITHUB_REPO}"

# Print the exact provider resource string for GitHub Actions:
echo "GCP_WIF_PROVIDER=projects/${GCP_PROJECT_NUMBER}/locations/global/workloadIdentityPools/github-pool/providers/github-provider"
echo "GCP_WIF_SERVICE_ACCOUNT=${DEPLOYER_SA}"
```

## 6. (Optional) Bind Pod Workload Identity for BigQuery & GCS

When you wire real BigQuery and GCS exports into the Go API pods:

```bash
gcloud iam service-accounts create go-grid-api-runtime \
  --display-name="Go Grid API Runtime (BigQuery & GCS)"

export APP_SA="go-grid-api-runtime@${GCP_PROJECT_ID}.iam.gserviceaccount.com"

gcloud projects add-iam-policy-binding "$GCP_PROJECT_ID" \
  --member="serviceAccount:${APP_SA}" \
  --role="roles/bigquery.jobUser"

gcloud projects add-iam-policy-binding "$GCP_PROJECT_ID" \
  --member="serviceAccount:${APP_SA}" \
  --role="roles/storage.objectAdmin"

gcloud iam service-accounts add-iam-policy-binding "$APP_SA" \
  --role="roles/iam.workloadIdentityUser" \
  --member="serviceAccount:${GCP_PROJECT_ID}.svc.id.goog[finance-reporting/go-grid-api-sa]"
```

## 7. Add GitHub Repository Variables

In GitHub → **Settings → Secrets and variables → Actions → Variables**, add:

| Variable Name | Example Value |
| :--- | :--- |
| `GCP_PROJECT_ID` | `my-finance-gcp-project` |
| `GCP_REGION` | `us-central1` |
| `ARTIFACT_REPO` | `finance-reporting` |
| `GKE_CLUSTER_NAME` | `finance-reporting-gke` |
| `GKE_CLUSTER_LOCATION` | `us-central1` |
| `GCP_WIF_PROVIDER` | `projects/123456789/locations/global/workloadIdentityPools/github-pool/providers/github-provider` |
| `GCP_WIF_SERVICE_ACCOUNT` | `github-gke-deployer@my-finance-gcp-project.iam.gserviceaccount.com` |
| `GCP_APP_SERVICE_ACCOUNT` *(optional)* | `go-grid-api-runtime@my-finance-gcp-project.iam.gserviceaccount.com` |

*(Optional: Create a GitHub Environment named `gke-prod` under **Settings → Environments** if you want manual reviewer approval before production deploys!)*

---

## 8. Local Container Test Before Pushing

```bash
docker compose up --build
# Frontend + proxied API: http://localhost:3000
# Direct Go API health:   http://localhost:8080/healthz
```
