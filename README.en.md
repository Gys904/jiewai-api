<p align="right">
    <a href="./README.md">中文</a> | <strong>English</strong> | <a href="./README.ja.md">日本語</a>
</p>

<div align="center">

# Jiewai API

_Access large language models through the standard OpenAI API format._

</div>

<p align="center">
  <a href="#deployment">Deployment</a>
  ·
  <a href="#version-and-upgrades">Version and Upgrades</a>
  ·
  <a href="#usage">Usage</a>
  ·
  <a href="#faq">FAQ</a>
  ·
  <a href="#related-projects">Related Projects</a>
</p>

## Features
1. Support for multiple large models:
   + [x] [OpenAI ChatGPT Series Models](https://platform.openai.com/docs/guides/gpt/chat-completions-api) (Supports [Azure OpenAI API](https://learn.microsoft.com/en-us/azure/ai-services/openai/reference))
   + [x] [Anthropic Claude Series Models](https://anthropic.com)
   + [x] [Google PaLM2 and Gemini Series Models](https://developers.generativeai.google)
   + [x] [Baidu Wenxin Yiyuan Series Models](https://cloud.baidu.com/doc/WENXINWORKSHOP/index.html)
   + [x] [Alibaba Tongyi Qianwen Series Models](https://help.aliyun.com/document_detail/2400395.html)
   + [x] [Zhipu ChatGLM Series Models](https://bigmodel.cn)
2. Supports access to multiple channels through **load balancing**.
3. Supports **stream mode** that enables typewriter-like effect through stream transmission.
4. Supports **multi-machine deployment**. [See here](#multi-machine-deployment) for more details.
5. Supports **token management** that allows setting token expiration time and usage count.
6. Supports **voucher management** that enables batch generation and export of vouchers. Vouchers can be used for account balance replenishment.
7. Supports **channel management** that allows bulk creation of channels.
8. Supports **user grouping** and **channel grouping** for setting different rates for different groups.
9. Supports channel **model list configuration**.
10. Supports **quota details checking**.
11. Supports **user invite rewards**.
12. Allows display of balance in USD.
13. Supports announcement publishing, recharge link setting, and initial balance setting for new users.
14. Offers rich **customization** options:
    1. Supports customization of system name, logo, and footer.
    2. Supports customization of homepage and about page using HTML & Markdown code, or embedding a standalone webpage through iframe.
15. Supports management API access through system access tokens.
16. Supports Cloudflare Turnstile user verification.
17. Supports user management and multiple user login/registration methods:
    + Email login/registration and password reset via email.
    + GitHub and Google sign-in and account linking. Configure the public site address and each provider's OAuth credentials in the admin settings. Register `/oauth/github` and `/oauth/google` on that origin as the respective callback paths.
18. Immediate support and encapsulation of other major model APIs as they become available.

## Version and Upgrades

The root [VERSION](./VERSION) file is the only place to set the Jiewai API version. The Go binary's `--version` output, the production frontend build, and the Dockerfile all use that value.

The Docker workflow will publish a `linux/amd64` image to `ghcr.io/<owner>/<repo>:<version>` only when a pushed stable `vX.Y.Z` tag exactly matches `VERSION`. A manual `workflow_dispatch` run builds the image for verification only. The release steps are in the Chinese README under [Version and Upgrades](./README.md#版本与升级).

Publishing the tag builds the image. Publish the corresponding stable [GitHub Release](https://github.com/Gys904/jiewai-api/releases) to attach the binary, checksum, and installation manifest for online upgrades. If upload fails, retry the failed upload job with the original build artifact. Do not overwrite a published package or rebuild it to fill in missing files.

Administrators can check for releases under System settings → Logs and maintenance. The managed `linux/amd64` image installs only a newer stable release whose installation manifest matches the launcher. The service waits for active requests and settlements before restarting. If draining or handoff times out, the current version resumes serving. Trial startup does not migrate the database. Back up and switch images manually for launcher changes, compatibility changes, or schema migrations; automatic rollback restores the program, not the database.

## Deployment

The initial account username is `root` and password is `123456`.

### Docker Compose from Source

From the project root, build and start Jiewai API.

```shell
docker compose up -d --build
```

Compose publishes Jiewai API on host port `3000` by default. To use a different host port, change the first number in the port mapping.

The Compose service is named `jiewai-api`. Compose stores MySQL data in `./data/mysql`, application data in `./data/jiewai-api`, and logs in `./logs`. The default MySQL user and database are both `jiewai_api`. The default SQLite filename is `jiewai-api.db`.

When upgrading an existing Compose deployment, stop the previous application container and switch to the target version. In the project root's `.env` file, set `JIEWAI_DATA_DIR` to the existing application data directory on the host. For MySQL or PostgreSQL, set `SQL_DSN` to the existing database connection string. For SQLite, set an explicit empty value with `SQL_DSN=` and set `SQLITE_PATH` to the existing database file's path inside the container, such as `/data/existing.db`. Then rerun the Compose command with the existing volume mappings.

### Private GHCR Image

Once the image is published, use an account with pull access and specify an explicit version tag when deploying or upgrading. Reuse the existing data volume or database when replacing a container. The deployment procedure is in the Chinese README under [Deploy from GHCR](./README.md#使用发布镜像).

### Nginx and HTTPS

```nginx
server{
   server_name example.com;  # Replace with your domain name

   location / {
          client_max_body_size  64m;
          proxy_http_version 1.1;
          proxy_pass http://localhost:3000;  # Modify your port accordingly
          proxy_set_header Host $host;
          proxy_set_header X-Forwarded-For $remote_addr;
          proxy_cache_bypass $http_upgrade;
          proxy_set_header Accept-Encoding gzip;
   }
}
```

Configure HTTPS with Let's Encrypt and Certbot.

```bash
# Install certbot on Ubuntu:
sudo snap install --classic certbot
sudo ln -s /snap/bin/certbot /usr/bin/certbot
# Generate certificates & modify Nginx configuration
sudo certbot --nginx
# Follow the prompts
# Restart Nginx
sudo service nginx restart
```

For general web deployment guidance, see the [website deployment tutorial](https://iamazing.cn/page/how-to-deploy-a-website).

### Manual Deployment

1. Install Node.js 24, pnpm 12.25.1, and Go. From the project root, build the frontend first, then the Go binary.

   ```shell
   sh web/build.sh && go build -ldflags "-s -w" -o jiewai-api
   ```

2. Run the binary.

   ```shell
   chmod u+x jiewai-api
   ./jiewai-api --port 3000 --log-dir ./logs
   ```

3. Sign in at [http://localhost:3000/](http://localhost:3000/).

### Multi-machine Deployment
1. Set the same `SESSION_SECRET` for all servers.
2. Set `SQL_DSN` and use MySQL instead of SQLite. All servers should connect to the same database.
3. Set the `NODE_TYPE` for all non-master nodes to `slave`.
4. Set `SYNC_FREQUENCY` for servers to periodically sync configurations from the database.
5. Non-master nodes can optionally set `FRONTEND_BASE_URL` to redirect page requests to the master server.
6. Install Redis separately on non-master nodes, and configure `REDIS_CONN_STRING` so that the database can be accessed with zero latency when the cache has not expired.
7. If the main server also has high latency accessing the database, Redis must be enabled and `SYNC_FREQUENCY` must be set to periodically sync configurations from the database.

Please refer to the [environment variables](#environment-variables) section for details on using environment variables.

## Configuration
The system is ready to use out of the box.

You can configure it by setting environment variables or command line parameters.

After the system starts, log in as the `root` user to further configure the system.

## Usage
Add your API Key on the `Channels` page, and then add an access token on the `Tokens` page.

Jiewai API accepts requests in the same format as the [OpenAI API](https://platform.openai.com/docs/api-reference/introduction).

Set the API Base in your client to the address of your Jiewai API deployment. Use the token generated in Jiewai API as the API Key. The exact API Base format depends on your client.

```mermaid
graph LR
    A(User)
    A --->|Request| B(Jiewai API)
    B -->|Relay Request| C(OpenAI)
    B -->|Relay Request| D(Azure)
    B -->|Relay Request| E(Other downstream channels)
```

To direct a request to a specific channel, append the channel ID to the token as shown in `Authorization: Bearer JIEWAI_API_KEY-CHANNEL_ID`.
Note that the token needs to be created by an administrator to specify the channel ID.

If the channel ID is not provided, load balancing will be used to distribute the requests to multiple channels.

The channel proxy uses `/v1/jiewai-api/proxy/:channelid/*target`. The response header `X-Jiewai-Request-Id` identifies the request in the logs. [API documentation](./docs/API.md)

### Environment Variables
1. `REDIS_CONN_STRING`: When set, Redis will be used as the storage for request rate limiting instead of memory.
    + Example: `REDIS_CONN_STRING=redis://default:redispw@localhost:49153`
2. `SESSION_SECRET`: When set, a fixed session key will be used to ensure that cookies of logged-in users are still valid after the system restarts.
    + Example: `SESSION_SECRET=random_string`
3. `SQL_DSN`: When set, the specified database will be used instead of SQLite. Please use MySQL version 8.0.
    + A MySQL example is `SQL_DSN=jiewai_api:jiewai_db_password@tcp(localhost:3306)/jiewai_api`.
4. Set `LOG_SQL_DSN` to use a separate MySQL or PostgreSQL database for the `logs` table.
    + If the MySQL user has access to the log database, you can use `LOG_SQL_DSN=jiewai_api:jiewai_db_password@tcp(localhost:3306)/jiewai_api_logs`.
5. `FRONTEND_BASE_URL`: When set, the specified frontend address will be used instead of the backend address.
    + Example: `FRONTEND_BASE_URL=<frontend-url>`
6. `MEMORY_CACHE_ENABLED`: Enables in-memory channel routing caches. Account balances and token limits are always updated in the database, without caching or batch writes. Defaults to `false`.
7. `SYNC_FREQUENCY`: When set, the system will periodically sync configurations from the database, with the unit in seconds. If not set, no sync will happen.
    + Example: `SYNC_FREQUENCY=60`
8. `NODE_TYPE`: When set, specifies the node type. Valid values are `master` and `slave`. If not set, it defaults to `master`.
    + Example: `NODE_TYPE=slave`
10. `CHANNEL_TEST_FREQUENCY`: When set, it periodically tests the channels, with the unit in minutes. If not set, no test will happen.
    + Example: `CHANNEL_TEST_FREQUENCY=1440`
11. `POLLING_INTERVAL`: The time interval (in seconds) between requests when updating channel balances and testing channel availability. Default is no interval.
    + Example: `POLLING_INTERVAL=5`
12. Request frequency limit:
    + `GLOBAL_API_RATE_LIMIT`: Global API rate limit (excluding relay requests), the maximum number of requests within three minutes per IP, default to 180.
    + `GLOBAL_WEL_RATE_LIMIT`: Global web speed limit, the maximum number of requests within three minutes per IP, default to 60.
15. Encoder cache settings:
    +`TIKTOKEN_CACHE_DIR`: By default, when the program starts, it will download the encoding of some common word elements online, such as' gpt-3.5 turbo '. In some unstable network environments or offline situations, it may cause startup problems. This directory can be configured to cache data and can be migrated to an offline environment.
    +`DATA_GYM_CACHE_DIR`: Currently, this configuration has the same function as' TIKTOKEN-CACHE-DIR ', but its priority is not as high as it.
16. `RELAY_TIMEOUT`: Relay timeout setting, measured in seconds, with no default timeout time set.
17. `RELAY_PROXY`: After setting up, use this proxy to request APIs.
18. `USER_CONTENT_REQUEST_TIMEOUT`: The timeout period for users to upload and download content, measured in seconds.
19. `USER_CONTENT_REQUEST_PROXY`: After setting up, use this agent to request content uploaded by users, such as images.
20. `SQLITE_BUSY_TIMEOUT`: SQLite lock wait timeout setting, measured in milliseconds, default to '3000'.
21. `GEMINI_SAFETY_SETTING`: Gemini's security settings are set to 'BLOCK-NONE' by default.
22. `GEMINI_VERSION`: The Gemini version used by Jiewai API, which defaults to 'v1'.
23. `ENABLE_METRIC`: Whether to disable channels based on request success rate, default not enabled, optional values are 'true' and 'false'.
24. `METRIC_QUEUE_SIZE`: Request success rate statistics queue size, default to '10'.
25. `METRIC_SUCCESS_RATE_THRESHOLD`: Request success rate threshold, default to '0.8'.
26. `INITIAL_ROOT_TOKEN`: If this value is set, a root user token with the value of the environment variable will be automatically created when the system starts for the first time.
27. `INITIAL_ROOT_ACCESS_TOKEN`: If this value is set, a system management token will be automatically created for the root user with a value of the environment variable when the system starts for the first time.

### Command Line Parameters

1. `--port <port_number>`: Specifies the port number on which the server listens. Defaults to `3000`.
    + Example: `--port 3000`
2. `--log-dir <log_dir>` sets the log directory, which defaults to `./logs`. The default filename is `jiewai-api-YYYYMMDD.log`. Set `ONLY_ONE_LOG_FILE=true` to use `jiewai-api.log`.
    + For example, use `--log-dir ./logs`.
3. `--version` prints the Jiewai API version and exits.
4. `--help`: Displays the command usage help and parameter descriptions.

## FAQ

1. How are requests charged?
    + Multiply each measured usage by its configured unit price, add the charges, and apply the user group multiplier. The total is rounded up once to eight decimal places and deducted directly from the balance.
    + A zero rate makes that mode free. Missing prices are not free. Switching the display label between CNY, USD, and a custom unit does not convert any amount.
2. Why might a call still fail if my account has enough balance?
    + Check the token's spending limit. Unlimited tokens still charge the account balance.
3. It says "No available channels" when trying to use a channel. What should I do?
    + Please check the user and channel group settings.
    + Also check the channel model settings.
4. Channel testing reports an error: "invalid character '<' looking for beginning of value"
    + This error occurs when the returned value is not valid JSON but an HTML page.
    + Most likely, the IP of your deployment site or the node of the proxy has been blocked by CloudFlare.
5. ChatGPT Next Web reports an error: "Failed to fetch"
    + Do not set `BASE_URL` during deployment.
    + Double-check that your interface address and API Key are correct.
6. Why is the page blank after deployment?
    + Check that `/api/status` responds at the deployment address and that the browser loads the frontend assets. If you built the binary manually, verify that the frontend was built first. [Manual deployment](#manual-deployment)
7. Which database should I use for a first installation?
    + Start v1.0.0 with an empty database. If you configure a separate log database, it must also be empty on first install. Set `SQLITE_PATH` to a new file for SQLite, or create a new MySQL or PostgreSQL database.

## Related Projects

* [FastGPT](https://github.com/labring/FastGPT): Knowledge question answering system based on the LLM
* [VChart](https://github.com/VisActor/VChart):  More than just a cross-platform charting library, but also an expressive data storyteller.
* [VMind](https://github.com/VisActor/VMind):  Not just automatic, but also fantastic. Open-source solution for intelligent visualization.
* [CherryStudio](https://github.com/CherryHQ/cherry-studio):  A cross-platform AI client that integrates multiple service providers and supports local knowledge base management.

## Note

This project is an open-source project. Please use it in compliance with OpenAI's [Terms of Use](https://openai.com/policies/terms-of-use) and **applicable laws and regulations**. It must not be used for illegal purposes.

Jiewai API builds on the original open-source work by JustSong.

When distributing Jiewai API or a derivative, preserve the original copyright notice `Copyright (c) 2023 JustSong` and the MIT license permission notice. [LICENSE](./LICENSE)

According to the MIT license, users should bear the risk and responsibility of using this project, and the developer of this open-source project is not responsible for this.
