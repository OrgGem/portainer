# Lưu log trên Amazon S3

Với Vector trên từng host Local hoặc Agent, xem [thiết lập S3 ở 11K](LOG-VECTOR-11K.md) để cấu hình kích thước lô và tạo bản nháp Lifecycle.

Phase 8 dành cho Docker Standalone local do Portainer quản lý qua Unix socket. Một nguồn có thể xuất JSONL vào Host và CSV lên S3 bằng hai quy tắc có cùng nguồn, khác đích. Các quy tắc liên tục cho cùng container dùng chung một lần đọc Docker. Mỗi quy tắc có hàng đợi riêng. Mẫu ở [Log mappings](LOG-MAPPINGS.md) quyết định cột, thứ tự, kiểu và cách lọc dữ liệu trước khi gửi.

## Cấp đích theo environment

1. Tạo bucket riêng cho log, bật Block Public Access và mã hóa mặc định. Chọn region của bucket. Cấp IAM role cho Portainer và Vector. Khuyến nghị thử bằng bucket test riêng với dữ liệu giả.
2. Trên máy chạy Portainer, khai báo danh sách đích được phép. Ví dụ cho file `.env` của [Compose overlay](compose.log-export.yaml) với cả Host và S3.

```dotenv
LOG_EXPORT_HOST_ROOT=/srv/portainer-logs
LOG_EXPORT_MAX_MIB=2048
LOG_EXPORT_VECTOR_BIN=/opt/vector/bin/vector
LOG_EXPORT_S3_TARGETS='[{"EnvironmentID":1,"Name":"archive-prod","Region":"ap-southeast-1","Bucket":"company-app-logs","Prefix":"prod/logs"}]'
```

Khi chạy binary, dùng `PORTAINER_LOG_EXPORT_S3_TARGETS` với cùng chuỗi JSON và `PORTAINER_VECTOR_BINARY` trỏ tới Vector. Chỉ cần `PORTAINER_LOG_EXPORT_ROOT` khi dùng cả Host. Portainer cần một thư mục tạm ghi được để tạo cấu hình Vector. Khởi động lại để áp dụng thay đổi danh sách. Không có danh sách hoặc danh sách không hợp lệ sẽ vô hiệu hóa toàn bộ đích S3. Host tiếp tục hoạt động nếu cấu hình Host hợp lệ.

3. Dùng bucket AWS S3 thông thường, tên không có dấu chấm. Prefix bắt buộc, tối đa 160 ký tự, ví dụ `prod/logs`. Mỗi đoạn gồm chữ ASCII, số, dấu gạch dưới, dấu gạch ngang hoặc dấu chấm ở giữa. Không dùng dấu gạch chéo đầu hoặc cuối. Tên đích duy nhất trong từng environment. Danh sách tối đa 128 mục. Không nhận endpoint tùy chỉnh, thông tin xác thực hoặc URL trong danh sách.
4. Global Admin tạo bí danh **S3** trong **Stack hoặc Container → Log export → Define an environment destination**. Có thể dùng lại bí danh đã tạo ở Phase 7A.
5. Mở **Log mappings → S3 destinations**, chọn environment, bí danh, bucket đã cấp. Kiểm tra đường dẫn rồi nhấn **Link destination**. Mọi quy tắc dùng chung bí danh đều chịu ảnh hưởng. Cần dừng xuất liên tục trước khi đổi đích. Thay đổi tên, bucket, region hoặc prefix trong danh sách khiến liên kết cũ mất hiệu lực. Cần liên kết lại. Các object đã ghi vẫn ở bucket cũ.
6. Mở lại nguồn, chọn đích, đặt đường dẫn tương đối, chọn định dạng và lưu. Thử **Export now** với khoảng ngắn, kiểm tra object và giải nén đối chiếu dữ liệu. Chỉ sau đó bật **Start continuous export**. Thao tác gửi dữ liệu và quản lý liên kết yêu cầu Global Admin.

## IAM và mã hóa

Dùng thông tin xác thực tạm thời qua EC2 instance role, ECS task role hoặc web identity mà cả server và tiến trình Vector đều đọc được. Với container, cấu hình quyền truy cập role ở hạ tầng chạy Portainer và truyền các biến môi trường cần thiết vào chính service Portainer. Nếu dùng token file, mount chỉ đọc tại đường dẫn có thể đọc từ cả hai tiến trình. Không đặt khóa tĩnh vào UI, Git, file Compose hoặc biến cấu hình đích. Không dùng profile cá nhân hoặc credential của tính năng backup.

- Quyền ghi tối thiểu là `s3:PutObject` trên ARN object bên dưới prefix của đích. Ví dụ `arn:aws:s3:::company-app-logs/prod/logs/env-1/s3-<destination-id>/*`. Với SSE-KMS, cấu hình thêm key policy và quyền KMS cần thiết. Không cần cấp quyền xóa object.
- **Check Lifecycle** dùng `s3:GetLifecycleConfiguration`, `s3:GetBucketVersioning` và `s3:GetBucketObjectLockConfiguration` trên bucket. Đây là các quyền đọc tùy chọn. Kết quả `Unknown` có thể do thiếu quyền hoặc lỗi mạng. Một lần đọc thành công không chứng minh quyền ghi.
- Portainer không yêu cầu quyền sửa Lifecycle. Việc gửi dữ liệu có thể phát sinh chi phí lưu trữ, PUT và KMS. Giám sát dung lượng và chi phí trên AWS.

## Retention và phiên bản object

Sau khi liên kết, màn hình hiển thị đường dẫn gốc như `s3://company-app-logs/prod/logs/env-1/s3-<destination-id>/`. Mỗi đích có ID riêng. Các đường dẫn mẫu bên dưới tính từ gốc đó.

- `continuous/stack-42/payments/access/api/rule-<id>/v3/YYYY/MM/DD/HH/<batch>.csv.gz`
- `manual/stack-42/payments/access/api/rule-<id>/v3/<job-id>.jsonl.gz`

Với **Raw text (.log)**, tên object kết thúc bằng `.log.gz`, có `Content-Type` là `text/plain` và `Content-Encoding` là `gzip`. Sau giải nén, mỗi dòng chứa giá trị của một trường, chẳng hạn `message` hoặc `app.note` trong [ví dụ tách trường từ văn bản](LOG-MAPPINGS.md#tách-trường-từ-văn-bản-và-ghi-file-log).

Cấu hình hai quy tắc S3 Lifecycle theo prefix. Ví dụ bên dưới minh họa thời hạn 30 và 7 ngày cho production. **Thay ID, xác minh prefix trên UI, kiểm tra yêu cầu lưu trữ và hợp nhất với các quy tắc đã có trước khi áp dụng trong AWS.** Chính sách có thể áp dụng cả với object cũ. Ghi đè toàn bộ cấu hình bucket có thể làm mất các quy tắc hiện hữu.

```json
{
  "Rules": [
    {
      "ID": "log-continuous-30d",
      "Status": "Enabled",
      "Filter": { "Prefix": "prod/logs/env-1/s3-<destination-id>/continuous/" },
      "Expiration": { "Days": 30 }
    },
    {
      "ID": "log-manual-7d",
      "Status": "Enabled",
      "Filter": { "Prefix": "prod/logs/env-1/s3-<destination-id>/manual/" },
      "Expiration": { "Days": 7 }
    }
  ]
}
```

Thời hạn trên S3 tính từ tuổi object. Thao tác xóa chạy bất đồng bộ. Nếu bucket bật hoặc từng bật versioning, cần xem xét riêng `NoncurrentVersionExpiration` và delete marker. Object Lock, legal hold hoặc thời hạn bắt buộc có thể giữ dữ liệu lâu hơn. Kiểm tra **Check Lifecycle** sau khi cấu hình. Giao diện hiển thị quy tắc theo số ngày, đang bật và bao phủ toàn bộ prefix tương ứng. Kiểm tra trực tiếp trên AWS với quy tắc theo tag, kích thước, ngày cố định, prefix hẹp hơn hoặc có điều kiện giữ một số phiên bản mới. Số ngày Host không được tự động chuyển sang S3.

## Bộ đệm đĩa tùy chọn

Mặc định Vector dùng hàng đợi RAM. Muốn lưu các sự kiện đang chờ trên đĩa, tạo thư mục riêng có quyền `0700` và do tài khoản chạy Portainer sở hữu. Không đặt trong thư mục log Host, DB hay backup. Khi chạy binary, đặt `PORTAINER_LOG_EXPORT_BUFFER_ROOT` và `PORTAINER_LOG_EXPORT_BUFFER_MIB`. Khi chạy Compose, đặt `LOG_EXPORT_BUFFER_ROOT`, `LOG_EXPORT_BUFFER_MIB` rồi thêm [compose.log-buffer.yaml](compose.log-buffer.yaml) sau overlay log export.

```bash
docker compose -f deploy/standalone/compose.yaml \
  -f deploy/standalone/compose.log-export.yaml \
  -f deploy/standalone/compose.log-buffer.yaml config -q
```

- Giới hạn cho mỗi lần bật quy tắc là 300–4096 MiB, mặc định 300 MiB. Dự trù tối đa bốn hàng đợi đang chạy, cộng dữ liệu cũ và chi phí quản lý của filesystem. Màn hình trạng thái hiển thị dung lượng file trên đĩa khi writer hoạt động. Dung lượng file có thể bao gồm phân đoạn đã xử lý nhưng chưa thu hồi. Khi đạt 90% sẽ có cảnh báo.
- Giữ nguyên đường dẫn và quyền truy cập qua các lần khởi động. Khi Portainer khởi động lại, Vector chỉ mở lại hàng đợi của cùng environment, đích, quy tắc, phiên bản, lần kích hoạt và người duyệt. Việc thay khóa tạm thời của cùng IAM role không đổi đường dẫn. Không chuyển thư mục hàng đợi sang bucket khác.
- Việc dừng rồi bật lại hoặc thay đổi phiên bản sẽ tách hàng đợi. Dữ liệu chưa gửi của lần trước được giữ riêng, không tự gửi sang đích mới và không bị tác vụ retention Host xóa. Kiểm tra dung lượng định kỳ. Khi cần xử lý hàng đợi cũ, dừng writer liên quan, sao lưu, đối soát object với đích gốc và xin xác nhận trước khi dọn.
- Hàng đợi chỉ bảo vệ dữ liệu mà Vector đã ghi xuống đĩa. Các sự kiện còn ở Docker, kênh Go, stdin hoặc đang xử lý vẫn có thể mất hoặc lặp lại khi chuyển trạng thái. Cần quota filesystem riêng để khống chế dung lượng tổng.

## Giới hạn và khôi phục

- Vector 0.63.0 dùng sink `aws_s3`, chia theo giờ UTC và phiên bản quy tắc. Mỗi lô có ngưỡng 10 MiB hoặc 5 phút. Tên object chứa UUID, phần mở rộng theo codec và `Content-Encoding: gzip`. **Export now** dùng AWS SDK cho Go, giới hạn 64 MiB trước nén, 24 giờ dữ liệu và 2 phút chạy. Portainer chỉ xác nhận tác vụ thủ công thành công khi nhận phản hồi PUT thành công.
- Bản này giới hạn bốn tiến trình ghi S3 đang hoạt động. Các replica của một quy tắc dùng chung tiến trình. Theo mặc định, mỗi tiến trình có hàng đợi 64 sự kiện trong RAM trước khi gom lô. Có thể thay bằng hàng đợi đĩa ở trên. Đây không phải giới hạn tổng bộ nhớ của tiến trình. Quota thư mục Host không áp dụng cho S3.
- Vector có retry. Nếu ghi vào hàng đợi bị chặn quá 3 giây, Portainer dừng tiến trình bị kẹt và thử khởi động lại. Dừng quy tắc bình thường cho phép tối đa 30 giây để gửi lô cuối. Mất kết nối kéo dài, restart, thu hồi quyền hoặc dừng đột ngột có thể làm mất dữ liệu chưa gửi. Không bảo đảm giao nhận đúng một lần. Bộ đếm liên tục ghi nhận dữ liệu đã chuyển cho Vector. Kiểm tra object thực tế trên AWS để xác nhận giao nhận.
- Khi đổi quyền, kiểm tra lại cả IAM của workload và quyền Global Admin của tài khoản bật quy tắc. Cần thử với IAM thực tế trước khi dùng production. Bộ kiểm thử tự động sử dụng S3 mô phỏng trên loopback.
